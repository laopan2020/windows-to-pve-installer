package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sort"
)

// injectFiles 把文件作为根目录文件注入 ISO 副本（带 Rock Ridge NM 长文件名）
func injectFiles(src, dst string, files map[string][]byte) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	fi, _ := out.Stat()
	pos := (fi.Size() + sectorSize - 1) / sectorSize * sectorSize
	if err := out.Truncate(pos); err != nil {
		return err
	}
	type placed struct {
		name string
		lba  uint32
		size int
	}
	var placedFiles []placed
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		content := files[name]
		if _, err := out.WriteAt(content, pos); err != nil {
			return err
		}
		placedFiles = append(placedFiles, placed{name, uint32(pos / sectorSize), len(content)})
		pos += int64((len(content) + sectorSize - 1) / sectorSize * sectorSize)
	}
	if err := out.Truncate(pos); err != nil {
		return err
	}
	pvd := make([]byte, sectorSize)
	if _, err := out.ReadAt(pvd, 16*sectorSize); err != nil {
		return err
	}
	root := pvd[156:190]
	rootLBA := binary.LittleEndian.Uint32(root[2:6])
	rootSize := binary.LittleEndian.Uint32(root[10:14])
	dirData := make([]byte, rootSize)
	if _, err := out.ReadAt(dirData, int64(rootLBA)*sectorSize); err != nil {
		return err
	}
	// 找到根目录最后一条记录的末尾，在其后追加。
	// 注意：目录记录不跨扇区，扇区末尾有零填充，后面还有下一扇区的记录。
	// 旧实现一遇到填充就停并从那里写，PVE ISO 根目录第一扇区只剩 28 字节
	// 填充，对齐到下一扇区后把 .base/.installer 等条目整片覆盖了，
	// 安装器挂 squashfs 时找不到 /mnt/.base（2026-12-30 QEMU 实测）。
	off := 0
	lastEnd := 0
	for off < len(dirData) {
		l := int(dirData[off])
		if l == 0 {
			// 跳过扇区填充，继续看下一扇区还有没有记录
			off = (off/sectorSize + 1) * sectorSize
			continue
		}
		off += l
		lastEnd = off
	}
	off = lastEnd
	rrNames := map[string]string{
		"ANSWER.TOML;1":  "answer.toml",
		"AUTO_INS.TOM;1": "auto-installer-mode.toml",
		"PROXMOX_FB;1":   "proxmox-first-boot",
	}
	for _, pf := range placedFiles {
		rr := rrNames[pf.name]
		nmLen := 5 + len(rr)
		recLen := 33 + len(pf.name)
		if recLen%2 == 1 {
			recLen++
		}
		recLen += nmLen
		if recLen%2 == 1 {
			recLen++
		}
		if off%sectorSize+recLen > sectorSize {
			off = (off/sectorSize + 1) * sectorSize
		}
		if off+recLen > len(dirData) {
			return fmt.Errorf("ISO 根目录无空闲，无法注入 %s", pf.name)
		}
		rec := make([]byte, recLen)
		rec[0] = byte(recLen)
		binary.LittleEndian.PutUint32(rec[2:6], pf.lba)
		binary.BigEndian.PutUint32(rec[6:10], pf.lba)
		binary.LittleEndian.PutUint32(rec[10:14], uint32(pf.size))
		binary.BigEndian.PutUint32(rec[14:18], uint32(pf.size))
		rec[18] = 126
		rec[19], rec[20] = 1, 1
		binary.LittleEndian.PutUint16(rec[28:30], 1)
		binary.BigEndian.PutUint16(rec[30:32], 1)
		rec[32] = byte(len(pf.name))
		copy(rec[33:], pf.name)
		su := 33 + len(pf.name)
		if su%2 == 1 {
			su++
		}
		rec[su], rec[su+1] = 'N', 'M'
		rec[su+2] = byte(nmLen)
		rec[su+3] = 1
		rec[su+4] = 0
		copy(rec[su+5:], rr)
		if _, err := out.WriteAt(rec, int64(rootLBA)*sectorSize+int64(off)); err != nil {
			return err
		}
		off += recLen
	}
	volSectors := uint32(pos / sectorSize)
	buf4 := make([]byte, 4)
	binary.LittleEndian.PutUint32(buf4, volSectors)
	out.WriteAt(buf4, 16*sectorSize+80)
	binary.BigEndian.PutUint32(buf4, volSectors)
	out.WriteAt(buf4, 16*sectorSize+84)
	return nil
}
