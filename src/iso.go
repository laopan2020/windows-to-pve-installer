package main

// ISO9660 最小解析：提取 /boot/linux26、/boot/initrd.img，
// 并生成注入了 answer.toml 的 ISO 副本（proxmox.iso）。
// 注入方式：PVE 自动安装 fetch-from iso 时，安装器在 ISO 根目录找 answer.toml，
// 并要求内核参数 proxmox-start-auto-installer。prepare-iso 的本质就是往 ISO 里
// 加 answer.toml 并改引导配置；我们走 GRUB 直引内核，只需 ISO 内有 answer.toml。
// 实现：复制原 ISO，在根目录追加一个文件条目太复杂（要改目录记录），
// 改用更稳的办法——把 answer.toml 作为第二个 initrd 之外的 cpio 附加？不行。
// 实际采用：重写 ISO 目录：在原 ISO 末尾追加 answer.toml 数据，
// 并在根目录记录区空闲处写入新目录项，更新根目录大小。
// 若根目录无空闲，则回退：answer.toml 放 C:\pve-install，由 first-boot 不处理——
// 因此这里实现完整的目录项追加，根目录通常有填充空闲。

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const sectorSize = 2048

type dirEntry struct {
	name   string
	extent uint32 // LBA
	size   uint32
	isDir  bool
	recOff int64 // 目录记录在文件中的偏移
	recLen int
}

func readSectors(f *os.File, lba uint32, size uint32) ([]byte, error) {
	buf := make([]byte, size)
	_, err := f.ReadAt(buf, int64(lba)*sectorSize)
	return buf, err
}

// parseDir 解析一个目录区，返回条目列表
func parseDir(f *os.File, lba, size uint32) ([]dirEntry, error) {
	data, err := readSectors(f, lba, size)
	if err != nil {
		return nil, err
	}
	var entries []dirEntry
	off := 0
	for off < len(data) {
		recLen := int(data[off])
		if recLen == 0 {
			// 跳到下一扇区
			off = (off/sectorSize + 1) * sectorSize
			continue
		}
		rec := data[off : off+recLen]
		nameLen := int(rec[32])
		name := string(rec[33 : 33+nameLen])
		// 去掉 ;1 版本后缀
		if i := strings.Index(name, ";"); i >= 0 {
			name = name[:i]
		}
		name = strings.TrimSuffix(name, ".")
		entries = append(entries, dirEntry{
			name:   name,
			extent: binary.LittleEndian.Uint32(rec[2:6]),
			size:   binary.LittleEndian.Uint32(rec[10:14]),
			isDir:  rec[25]&2 != 0,
			recOff: int64(lba)*sectorSize + int64(off),
			recLen: recLen,
		})
		off += recLen
	}
	return entries, nil
}

// findFile 在 ISO 里按路径找文件（不区分大小写，兼容 Rock Ridge 前的 8.3 名）
func findFile(f *os.File, path string) (*dirEntry, error) {
	// 主卷描述符在扇区 16，根目录记录在偏移 156
	pvd, err := readSectors(f, 16, sectorSize)
	if err != nil {
		return nil, err
	}
	if string(pvd[1:6]) != "CD001" {
		return nil, fmt.Errorf("不是 ISO9660 镜像")
	}
	root := pvd[156:190]
	lba := binary.LittleEndian.Uint32(root[2:6])
	size := binary.LittleEndian.Uint32(root[10:14])

	parts := strings.Split(strings.Trim(path, "/"), "/")
	var cur *dirEntry
	for i, part := range parts {
		entries, err := parseDir(f, lba, size)
		if err != nil {
			return nil, err
		}
		found := false
		for j := range entries {
			if strings.EqualFold(entries[j].name, part) {
				cur = &entries[j]
				lba, size = cur.extent, cur.size
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("ISO 内找不到 %s（在 %s 处中断）", path, strings.Join(parts[:i+1], "/"))
		}
	}
	return cur, nil
}

func extract(f *os.File, e *dirEntry, dst string) error {
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.CopyN(out, io.NewSectionReader(f, int64(e.extent)*sectorSize, int64(e.size)), int64(e.size))
	return err
}

// prepareISO 提取内核/initrd，并生成带 answer.toml 的 proxmox.iso。
// targetConf 是目标盘定位信息（/pve-target.conf 内容），写进小 initrd。
func prepareISO(isoPath, workDir, answer, targetConf string) error {
	f, err := os.Open(isoPath)
	if err != nil {
		return err
	}
	defer f.Close()

	for _, item := range []struct{ iso, local string }{
		{"/boot/linux26", "linux26"},
		{"/boot/initrd.img", "initrd.img"},
	} {
		e, err := findFile(f, item.iso)
		if err != nil {
			// 兼容大小写/命名差异
			e, err = findFile(f, strings.ToUpper(item.iso))
			if err != nil {
				return err
			}
		}
		if err := extract(f, e, filepath.Join(workDir, item.local)); err != nil {
			return err
		}
		logf("已提取 %s", item.iso)
	}

	// 复制 ISO 并注入 answer.toml + auto-installer-mode.toml（官方 prepare-iso 同款）
	dst := filepath.Join(workDir, "proxmox.iso")
	mode := "mode = \"iso\"\npartition_label = \"proxmox-ais\"\n\n[http]\n"
	if err := injectFiles(isoPath, dst, map[string][]byte{
		"ANSWER.TOML;1":  []byte(answer),
		"AUTO_INS.TOM;1": []byte(mode),
	}); err != nil {
		return err
	}
	logf("已生成带 answer.toml 的 proxmox.iso（留在硬盘，重启后由小 initrd 扫描加载）")

	// 小 initrd：原 initrd + /pve-init 脚本，约 55MB。旧合并 initrd
	// 约 1.9GB 在 UEFI 连续内存分配失败（8GB 虚拟机实测），已删除。
	small := filepath.Join(workDir, "initrd-small.img")
	if err := makeSmallInitrd(filepath.Join(workDir, "initrd.img"), small, targetConf); err != nil {
		return fmt.Errorf("生成小 initrd 失败: %w", err)
	}

	// proxmox.iso 必须保留：小 initrd 方案重启后从硬盘分区读它
	return nil
}
