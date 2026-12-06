//go:build windows

package server

import (
	"fmt"
	"syscall"
	"unsafe"
)

const swShowNormal = 1

func defaultOpenExternal(targetURL string) error {
	safeURL, err := validateExternalHTTPURL(targetURL)
	if err != nil {
		return err
	}
	verbPtr, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	urlPtr, err := syscall.UTF16PtrFromString(safeURL)
	if err != nil {
		return err
	}
	shell32 := syscall.NewLazyDLL("shell32.dll")
	proc := shell32.NewProc("ShellExecuteW")
	if err := proc.Find(); err != nil {
		return err
	}
	ret, _, callErr := proc.Call(
		0,
		uintptr(unsafe.Pointer(verbPtr)),
		uintptr(unsafe.Pointer(urlPtr)),
		0,
		0,
		uintptr(swShowNormal),
	)
	if ret <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteW failed (code %d): %w", ret, callErr)
		}
		return fmt.Errorf("ShellExecuteW failed (code %d)", ret)
	}
	return nil
}
