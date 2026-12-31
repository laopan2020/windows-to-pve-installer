#!/bin/sh
export PATH=/sbin:/bin:/usr/bin:/usr/sbin
echo "[pve-init] small-initrd mode: looking for proxmox.iso on disk partitions"

/bin/mount -nt proc proc /proc 2>/dev/null
mount -nt sysfs sysfs /sys 2>/dev/null
mount -t devtmpfs devtmpfs /dev 2>/dev/null
echo /sbin/mdev >/proc/sys/kernel/hotplug 2>/dev/null
/sbin/mdev -s 2>/dev/null

# 路径写死，不从内核参数读：自注入参数会被安装器带进已安装系统
isopath=/pve-install/proxmox.iso
partuuid=
echo "[pve-init] isopath=$isopath"

# 加载全部 modalias 对应驱动（存储控制器等），和原版 init 同思路
for fn in $(find /sys/devices -name modalias 2>/dev/null); do
    alias=$(cat "$fn" 2>/dev/null)
    [ -n "$alias" ] && modprobe -q "$alias" 2>/dev/null
done
for mod in ntfs3 exfat isofs usb-storage uas virtio_blk nvme ahci sd_mod sr_mod; do
    modprobe -q "$mod" 2>/dev/null
done
/sbin/mdev -s 2>/dev/null

mkdir -p /host
found=
hostdev=
iso_in_ram=
# 设备可能还没就绪，重试几轮
for try in 1 2 3 4 5 6 7 8 9 10; do
    for dev in /dev/sd*[0-9] /dev/nvme*n*p* /dev/vd*[0-9] /dev/mmcblk*p* /dev/hd*[0-9] \
               /dev/sd[a-z] /dev/nvme*n[0-9] /dev/vd[a-z]; do
        [ -b "$dev" ] || continue
        # partuuid 指定时优先只试匹配分区（blkid 输出含 PARTUUID="..."）
        if [ -n "$partuuid" ]; then
            blkid "$dev" 2>/dev/null | grep -qi "PARTUUID=\"$partuuid\"" || continue
        fi
        fstype=$(blkid "$dev" 2>/dev/null | sed -n 's/.* TYPE="\([^"]*\)".*/\1/p')
        case "$fstype" in
            ntfs)  mtype=ntfs3 ;;
            vfat)  mtype=vfat ;;
            ext2|ext3|ext4) mtype=ext4 ;;
            exfat) mtype=exfat ;;
            *) continue ;;
        esac
        if mount -t "$mtype" -o ro "$dev" /host 2>/dev/null; then
            if [ -f "/host$isopath" ]; then
                echo "[pve-init] found $isopath on $dev ($fstype)"
                found="/host$isopath"
                hostdev="$dev"
                break
            fi
            umount /host 2>/dev/null
        fi
    done
    [ -n "$found" ] && break
    # partuuid 没命中就放开全分区扫描再试
    if [ -n "$partuuid" ] && [ "$try" -ge 3 ]; then
        echo "[pve-init] partuuid not matched, scanning all partitions"
        partuuid=
    fi
    sleep 2
    /sbin/mdev -s 2>/dev/null
done

if [ -z "$found" ]; then
    echo "[pve-init] WARNING: proxmox.iso not found on any partition, falling back to stock init search"
    exec /init.orig
fi

isosize=$(stat -c %s "$found" 2>/dev/null)
availkb=$(sed -n 's/^MemAvailable:[[:space:]]*\([0-9]*\).*/\1/p' /proc/meminfo)
echo "[pve-init] ISO size=${isosize} bytes, MemAvailable=${availkb} kB"
# 内存够（ISO + 约 1.5GB 安装器余量）就复制到内存根目录再卸载源分区：
# 这样安装器清目标盘时源分区不挡道。内存不够则符号链接，loop 直接挂源文件
# （此时 ISO 所在盘不能是安装目标盘，否则分区会失败）。
needkb=$(( isosize / 1024 + 1500000 ))
if [ -n "$availkb" ] && [ "$availkb" -gt "$needkb" ]; then
    # 复制到单独 tmpfs（size 放开），不靠 rootfstype=ramfs 内核参数：
    # 默认 tmpfs rootfs 有大小上限，ISO 复制进去会 write error。
    mkdir -p /ram
    mount -t tmpfs -o size=90% tmpfs /ram 2>/dev/null
    echo "[pve-init] copying ISO to RAM (tmpfs), please wait..."
    if cp "$found" /ram/proxmox.iso; then
        echo "[pve-init] copy done"
        ln -s /ram/proxmox.iso /proxmox.iso
        iso_in_ram=1
    else
        echo "[pve-init] copy failed, using symlink instead"
        rm -f /proxmox.iso /ram/proxmox.iso
        ln -s "$found" /proxmox.iso
    fi
else
    echo "[pve-init] low RAM, using symlink to ISO on disk"
    ln -s "$found" /proxmox.iso
fi


# 清盘逻辑（2026-12-30 多轮真机 install.log 证实）：
# 旧 PVE 布局的 LVM 标签在旧 p3 起始处（约 316MB 偏移），只清旧分区头
# 够不到；官方安装器新建 p1/p2/p3 后，新 p3 起始处正好压着旧 LVM 标签，
# pvcreate 因残留签名拒绝（Can't open exclusively / device has a
# signature / wipefs busy，dmsetup/pvs/holders 均空，与占用无关）。
# 最优做法：ISO 进内存、源分区卸载验证后，对 exe 选定的目标盘（已
# 弹窗二次确认）整盘 blkdiscard（不可用/失败/验不过则 dd 清零前 1GB +
# 尾部 16MB，覆盖未来分区签名位置），再刷新分区表交给官方安装器。
# 前提是源分区必须先彻底卸载验证，否则分区表重读会被挂载挡住。
log() { echo "[pve-init] $*" | tee -a /pve-init.log; }
cd /
sync
if [ -n "$iso_in_ram" ]; then
    # 彻底卸载源分区并验证：umount 必须成功且 /proc/mounts 无残留
    unmounted=
    for try in 1 2 3 4 5; do
        umount /host 2>/dev/null
        if ! grep -q " /host " /proc/mounts && ! grep -q "^$hostdev " /proc/mounts; then
            unmounted=1; break
        fi
        log "source $hostdev still mounted (try $try), holders:"
        fuser -m /host 2>&1 | tee -a /pve-init.log
        # 杀掉占用 /host 的进程（不杀自己 PID 1）
        for pid in $(fuser -m /host 2>/dev/null); do
            [ "$pid" != "$$" ] && [ "$pid" != "1" ] && kill -9 "$pid" 2>/dev/null
        done
        sleep 1
    done
    if [ -z "$unmounted" ]; then
        log "ERROR: cannot unmount ISO source $hostdev, refusing to start installer"
        log "mounts:"; cat /proc/mounts | tee -a /pve-init.log
        echo "[pve-init] dropping to shell for manual fix (umount /host, then exec /init.orig)"
        exec /bin/sh
    fi
    log "ISO source $hostdev unmounted and verified clean"
    # loop 残留检查（我们没建 loop，源文件符号链接模式除外）
    losetup -a 2>/dev/null | tee -a /pve-init.log
else
    log "WARNING: ISO not in RAM, source $hostdev stays mounted; target disk must differ from ISO disk"
fi

# 停旧 LVM/swap（旧 VG 被激活会占住分区、挡分区表重读）
swapoff -a 2>/dev/null
lvm vgchange -an 2>/dev/null
dmsetup remove_all 2>/dev/null
lvm dmsetup remove_all 2>/dev/null

# 清目标盘头部签名区（见上方注释）。只在 ISO 已进内存、源分区已卸载
# 验证时做；定位不确定宁可跳过并打日志，绝不清错盘。
if [ -n "$iso_in_ram" ]; then
    PVE_TARGET_NAME= PVE_TARGET_SERIAL= PVE_TARGET_MODEL= PVE_TARGET_BUS= PVE_TARGET_SIZE=
    . /pve-target.conf 2>/dev/null
    log "target from exe: name=$PVE_TARGET_NAME serial=$PVE_TARGET_SERIAL model=$PVE_TARGET_MODEL bus=$PVE_TARGET_BUS size=$PVE_TARGET_SIZE"
    norm() { echo "$1" | tr 'A-Z' 'a-z' | tr -cd 'a-z0-9'; }
    generic_serial() {
        s=$(norm "$1")
        [ -z "$s" ] && return 0
        t=$(echo "$s" | tr -d '0')
        [ -z "$t" ] && return 0
        [ "$t" = "1" ] && return 0
        # 全同字符占位序列号
        first=$(echo "$s" | cut -c1)
        [ -z "$(echo "$s" | tr -d "$first")" ] && return 0
        return 1
    }
    disks=
    for d in /dev/sd[a-z] /dev/vd[a-z] /dev/hd[a-z] /dev/nvme[0-9]n[0-9] /dev/mmcblk[0-9]; do
        [ -b "$d" ] && disks="$disks $d"
    done
    log "whole disks:$disks"
    disk_size() { blockdev --getsize64 "$1" 2>/dev/null; }
    size_ok() {
        [ -z "$PVE_TARGET_SIZE" ] && return 0
        [ "$PVE_TARGET_SIZE" = "0" ] && return 0
        sz=$(disk_size "$1")
        [ -n "$sz" ] || return 1
        diff=$((sz - PVE_TARGET_SIZE))
        [ "$diff" -lt 0 ] && diff=$((-diff))
        tol=$((PVE_TARGET_SIZE / 50 + 1073741824))
        [ "$diff" -le "$tol" ]
    }
    disk_serial() { cat "/sys/block/${1#/dev/}/device/serial" 2>/dev/null; }
    disk_model() { cat "/sys/block/${1#/dev/}/device/model" 2>/dev/null; }
    target=
    # 1) 有效序列号唯一匹配（包含匹配，兼容型号前缀/填充差异）
    if ! generic_serial "$PVE_TARGET_SERIAL"; then
        want=$(norm "$PVE_TARGET_SERIAL"); matches=; count=0
        for d in $disks; do
            s=$(norm "$(disk_serial "$d")")
            [ -z "$s" ] && continue
            generic_serial "$s" && continue
            case "$s" in *"$want"*) matches="$matches $d"; count=$((count+1)); continue;; esac
            case "$want" in *"$s"*) matches="$matches $d"; count=$((count+1));; esac
        done
        log "serial match: count=$count disks=$matches"
        [ "$count" = "1" ] && target=$(echo "$matches" | tr -d ' ')
    else
        log "serial generic/invalid, skipping serial match"
    fi
    # 2) exe 推断/手动盘名（容量校验 + 有效序列号明显对不上则拒绝）
    if [ -z "$target" ] && [ -n "$PVE_TARGET_NAME" ] && [ -b "/dev/$PVE_TARGET_NAME" ]; then
        d="/dev/$PVE_TARGET_NAME"
        if size_ok "$d"; then
            s=$(norm "$(disk_serial "$d")"); want=$(norm "$PVE_TARGET_SERIAL")
            if generic_serial "$PVE_TARGET_SERIAL" || generic_serial "$s" || [ -z "$s" ]; then
                target="$d"; log "name match: $target"
            else
                case "$s" in *"$want"*) target="$d"; log "name+serial match: $target";; *) log "name match rejected: serial mismatch on $d";; esac
            fi
        else
            log "name match rejected: size mismatch on $d"
        fi
    fi
    # 3) 型号+容量唯一匹配
    if [ -z "$target" ] && [ -n "$PVE_TARGET_MODEL" ]; then
        want=$(norm "$PVE_TARGET_MODEL"); matches=; count=0
        for d in $disks; do
            m=$(norm "$(disk_model "$d")")
            [ -z "$m" ] && continue
            case "$m" in *"$want"*|"$want") :;; *) case "$want" in *"$m"*) :;; *) continue;; esac;; esac
            size_ok "$d" || continue
            matches="$matches $d"; count=$((count+1))
        done
        log "model+size match: count=$count disks=$matches"
        [ "$count" = "1" ] && target=$(echo "$matches" | tr -d ' ')
    fi
    # 4) 单盘兜底（已 弹窗二次确认，单盘无清错风险，容量大致一致）
    if [ -z "$target" ]; then
        count=0; only=
        for d in $disks; do count=$((count+1)); only="$d"; done
        if [ "$count" = "1" ] && size_ok "$only"; then
            target="$only"; log "single disk fallback: $target"
        fi
    fi
    if [ -z "$target" ]; then
        log "WARNING: target disk not located uniquely, skipping head wipe"
    elif grep -qE "^${target}(p?[0-9]+)? " /proc/mounts; then
        log "ERROR: target $target still mounted, skipping head wipe"
        grep -E "^${target}" /proc/mounts | tee -a /pve-init.log
    else
        log "wiping target disk $target (blkdiscard, else dd first 1GB + tail 16MB)"
        dd_head_tail() {
            dd if=/dev/zero of="$target" bs=1048576 count=1024 conv=notrunc 2>>/pve-init.log || return 1
            sz=$(disk_size "$target")
            if [ -n "$sz" ] && [ "$sz" -gt 33554432 ]; then
                seek=$((sz / 1048576 - 16))
                dd if=/dev/zero of="$target" bs=1048576 count=16 seek="$seek" conv=notrunc 2>>/pve-init.log || return 1
            fi
            return 0
        }
        wiped=
        if command -v blkdiscard >/dev/null 2>&1; then
            if blkdiscard "$target" 2>>/pve-init.log; then
                # 验证前 1GB 确实读回全零（个别虚拟盘 discard 后仍回旧数据）
                nz=$(dd if="$target" bs=1048576 count=1024 2>/dev/null | tr -d '\0' | wc -c)
                nz=$(echo "$nz" | tr -d ' ')
                if [ "$nz" = "0" ]; then
                    wiped=blkdiscard; log "blkdiscard ok, first 1GB verified zero"
                else
                    log "blkdiscard left $nz nonzero bytes in first 1GB, falling back to dd"
                fi
            else
                log "blkdiscard failed/unsupported, falling back to dd"
            fi
        fi
        if [ -z "$wiped" ]; then
            if dd_head_tail; then wiped=dd; log "dd head 1GB + tail 16MB done"; else log "ERROR: dd wipe failed on $target"; fi
        fi
        sync
        partprobe "$target" 2>/dev/null
        blockdev --rereadpt "$target" 2>/dev/null
        udevadm settle 2>/dev/null
        /sbin/mdev -s 2>/dev/null
        sleep 1
        sig=$(blkid -p "$target" 2>/dev/null)
        log "blkid $target after wipe: ${sig:-<empty>}"
        if [ -n "$sig" ] && [ "$wiped" = "blkdiscard" ]; then
            log "signature remains after blkdiscard, dd head+tail and recheck"
            dd_head_tail; sync
            partprobe "$target" 2>/dev/null; blockdev --rereadpt "$target" 2>/dev/null
            udevadm settle 2>/dev/null; /sbin/mdev -s 2>/dev/null; sleep 1
            sig=$(blkid -p "$target" 2>/dev/null)
            log "blkid $target after dd: ${sig:-<empty>}"
        fi
        [ -z "$sig" ] && log "target disk head wiped and verified clean (blkid empty)"
    fi
else
    log "WARNING: ISO not in RAM, skipping target head wipe"
fi

# 刷新所有整盘分区表并等 udev 安静，确保安装器看到干净状态
for d in /dev/sd[a-z] /dev/vd[a-z] /dev/hd[a-z] /dev/nvme[0-9]n[0-9]; do
    [ -b "$d" ] || continue
    partprobe "$d" 2>/dev/null
    blockdev --rereadpt "$d" 2>/dev/null
done
udevadm settle 2>/dev/null
/sbin/mdev -s 2>/dev/null
sleep 1

# 最终验证：目标类磁盘分区不得有任何挂载残留（ISO 在内存时）
if [ -n "$iso_in_ram" ]; then
    left=$(grep -E "^/dev/(sd|vd|hd|nvme|mmcblk)" /proc/mounts)
    if [ -n "$left" ]; then
        log "ERROR: disk partitions still mounted, refusing to start installer:"
        echo "$left" | tee -a /pve-init.log
        exec /bin/sh
    fi
    log "verified: no disk partition mounted, partition tables refreshed"
fi

echo "[pve-init] handing over to stock /init.orig"
exec /init.orig
echo "[pve-init] exec /init.orig failed, dropping to shell"
exec /bin/sh
