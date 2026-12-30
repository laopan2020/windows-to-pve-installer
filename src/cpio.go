package main

import (
	"fmt"
	"io"
)

// newc cpio 追加辅助（小 initrd 用）。旧合并 initrd 已删除。
func writeNewcHeader(w io.Writer, name string, mode uint32, size int64) (int64, error) {
	nameSize := len(name) + 1
	hdr := fmt.Sprintf("070701%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x",
		0, mode, 0, 0, 1, 0, size, 0, 0, 0, 0, nameSize, 0)
	n, err := io.WriteString(w, hdr)
	if err != nil {
		return int64(n), err
	}
	n2, err := io.WriteString(w, name+"\x00")
	written := int64(n + n2)
	if err != nil {
		return written, err
	}
	pad, err := writePad(w, written, 4)
	return written + pad, err
}

func writePad(w io.Writer, written, align int64) (int64, error) {
	pad := (align - written%align) % align
	if pad == 0 {
		return 0, nil
	}
	n, err := w.Write(make([]byte, pad))
	return int64(n), err
}
