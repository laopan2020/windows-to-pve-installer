package main

// 纯 Windows API 枚举硬盘/网卡，不依赖 PowerShell/wmic
// （精简系统可能删了 PowerShell，2026-12-30 用户反馈）。

import (
	"encoding/binary"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procCreateFileW     = kernel32.NewProc("CreateFileW")
	procDeviceIoControl = kernel32.NewProc("DeviceIoControl")
	procCloseHandle     = kernel32.NewProc("CloseHandle")
	iphlpapi            = syscall.NewLazyDLL("iphlpapi.dll")
	procGetAdaptersAddr = iphlpapi.NewProc("GetAdaptersAddresses")
	shell32             = syscall.NewLazyDLL("shell32.dll")
	procShellExecuteW   = shell32.NewProc("ShellExecuteW")
)

const (
	ioctlStorageQueryProperty = 0x002D1400
	ioctlDiskGetLengthInfo    = 0x0007405C
)

func busTypeName(t uint32) string {
	switch t {
	case 1:
		return "SCSI"
	case 2, 3:
		return "ATA"
	case 7:
		return "USB"
	case 8:
		return "RAID"
	case 9:
		return "iSCSI"
	case 10:
		return "SAS"
	case 11:
		return "SATA"
	case 12:
		return "SD"
	case 13:
		return "MMC"
	case 17:
		return "NVMe"
	default:
		return fmt.Sprintf("Bus%d", t)
	}
}

// enumDisks 逐个打开 \\.\PhysicalDriveN，用 IOCTL 查型号/序列号/总线/容量。
func enumDisks() ([]winDisk, error) {
	var disks []winDisk
	var lastErr uintptr
	for n := 0; n < 16; n++ {
		path, _ := syscall.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, n))
		// 虚拟机/精简系统上 access=0 可能被拒，依次放宽尝试
		var h uintptr
		for _, access := range []uintptr{0x80000000, 0xC0000000, 0} { // GENERIC_READ, READ|WRITE, 0
			var errno error
			h, _, errno = procCreateFileW.Call(
				uintptr(unsafe.Pointer(path)), access,
				0x00000007, // FILE_SHARE_READ|WRITE|DELETE
				0, 3, 0, 0, // OPEN_EXISTING
			)
			if h != ^uintptr(0) {
				break
			}
			if e, ok := errno.(syscall.Errno); ok {
				lastErr = uintptr(e)
			}
		}
		if h == ^uintptr(0) {
			// 错误码 2=盘不存在，逐个试探的正常结果，不打印吓用户
			if n < 4 && lastErr != 2 {
			}
			continue
		}
		d := winDisk{Number: n}
		// STORAGE_PROPERTY_QUERY{PropertyId=0(StorageDeviceProperty),QueryType=0}
		query := make([]byte, 12)
		buf := make([]byte, 4096)
		var ret uint32
		r, _, _ := procDeviceIoControl.Call(h, ioctlStorageQueryProperty,
			uintptr(unsafe.Pointer(&query[0])), uintptr(len(query)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)),
			uintptr(unsafe.Pointer(&ret)), 0)
		if r != 0 && ret >= 40 {
			// STORAGE_DEVICE_DESCRIPTOR 偏移：VendorId 20? 实际布局：
			// Version0 Size4 DeviceType8 Modifier9 Removable10 CmdQueue11
			// VendorIdOffset12 ProductIdOffset16 ProductRevisionOffset20
			// SerialNumberOffset24 BusType28 RawPropertiesLength32
			strAt := func(off uint32) string {
				if off == 0 || int(off) >= int(ret) {
					return ""
				}
				end := int(off)
				for end < int(ret) && buf[end] != 0 {
					end++
				}
				return strings.TrimSpace(string(buf[off:end]))
			}
			vendor := strAt(binary.LittleEndian.Uint32(buf[12:16]))
			product := strAt(binary.LittleEndian.Uint32(buf[16:20]))
			d.FriendlyName = strings.TrimSpace(vendor + " " + product)
			d.SerialNumber = strAt(binary.LittleEndian.Uint32(buf[24:28]))
			d.BusType = busTypeName(binary.LittleEndian.Uint32(buf[28:32]))
		}
		var length int64
		ret = 0
		r, _, _ = procDeviceIoControl.Call(h, ioctlDiskGetLengthInfo,
			0, 0,
			uintptr(unsafe.Pointer(&length)), 8,
			uintptr(unsafe.Pointer(&ret)), 0)
		if r != 0 && length > 0 {
			d.Size = uint64(length)
		}
		procCloseHandle.Call(h)
		// 虚拟盘型号/序列号/容量可能读不到，也要列出来可选
		if d.FriendlyName == "" {
			d.FriendlyName = "未知型号(虚拟盘?)"
		}
		if d.BusType == "" {
			d.BusType = "未知总线"
		}
		disks = append(disks, d)
	}
	if len(disks) == 0 {
		return nil, fmt.Errorf("未找到物理磁盘（最后错误码 %d，请确认以管理员运行）", lastErr)
	}
	return disks, nil
}

func wideStr(p unsafe.Pointer) string {
	if p == nil {
		return ""
	}
	var u []uint16
	for i := 0; ; i++ {
		c := *(*uint16)(unsafe.Add(p, i*2))
		if c == 0 || i > 512 {
			break
		}
		u = append(u, c)
	}
	return syscall.UTF16ToString(u)
}

// enumNICs 用 GetAdaptersAddresses 枚举以太网/无线网卡。
// IP_ADAPTER_ADDRESSES（x64）字段偏移按官方结构：
// Next8 Description64 FriendlyName72 PhysicalAddress80 PhysLen88
// IfType100 OperStatus104 TransmitLinkSpeed184
func enumNICs() ([]winNIC, error) {
	size := uint32(15000)
	var buf []byte
	for try := 0; try < 3; try++ {
		buf = make([]byte, size)
		r, _, _ := procGetAdaptersAddr.Call(0, 0, 0,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)))
		if r == 0 {
			break
		}
		if r != 111 { // ERROR_BUFFER_OVERFLOW
			return nil, fmt.Errorf("GetAdaptersAddresses 错误 %d", r)
		}
	}
	var nics []winNIC
	for p := unsafe.Pointer(&buf[0]); p != nil; {
		u32 := func(off int) uint32 { return *(*uint32)(unsafe.Add(p, off)) }
		ptr := func(off int) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Add(p, off)) }
		ifType := u32(100)
		if ifType == 6 || ifType == 71 { // 以太网 / 802.11
			physLen := u32(88)
			if physLen > 8 {
				physLen = 8
			}
			var mac []string
			for i := uint32(0); i < physLen; i++ {
				mac = append(mac, fmt.Sprintf("%02X", *(*byte)(unsafe.Add(p, 80+int(i)))))
			}
			status := "Down"
			if u32(104) == 1 { // IfOperStatusUp
				status = "Up"
			}
			speed := *(*uint64)(unsafe.Add(p, 184))
			speedStr := ""
			switch {
			case speed >= 1e9:
				speedStr = fmt.Sprintf("%.0f Gbps", float64(speed)/1e9)
			case speed > 0:
				speedStr = fmt.Sprintf("%.0f Mbps", float64(speed)/1e6)
			}
			if len(mac) == 6 {
				nics = append(nics, winNIC{
					Name:                 wideStr(ptr(72)),
					InterfaceDescription: wideStr(ptr(64)),
					MacAddress:           strings.Join(mac, "-"),
					Status:               status,
					LinkSpeed:            speedStr,
				})
			}
		}
		p = ptr(8) // Next
	}
	if len(nics) == 0 {
		return nil, fmt.Errorf("未找到网卡")
	}
	return nics, nil
}

// totalRAMGB 返回物理内存 GB（GlobalMemoryStatusEx），失败返回 0。
func totalRAMGB() float64 {
	proc := kernel32.NewProc("GlobalMemoryStatusEx")
	var st [64]byte
	*(*uint32)(unsafe.Pointer(&st[0])) = 64
	r, _, _ := proc.Call(uintptr(unsafe.Pointer(&st[0])))
	if r == 0 {
		return 0
	}
	total := *(*uint64)(unsafe.Pointer(&st[8])) // ullTotalPhys
	return float64(total) / 1e9
}

// openURL 用系统默认浏览器打开链接（ShellExecuteW，不依赖 PowerShell）。
func openURL(url string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	target, _ := syscall.UTF16PtrFromString(url)
	r, _, errno := procShellExecuteW.Call(0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0, 0, 1) // SW_SHOWNORMAL
	if r <= 32 { // ShellExecute 成功返回 >32
		return fmt.Errorf("ShellExecute 返回 %d（%v）", r, errno)
	}
	return nil
}
