//go:build windows

package telemetry

import (
	"fmt"
	"syscall"
	"unsafe"
)

func platformOSVersion() string {
	ntdll := syscall.NewLazyDLL("ntdll.dll")
	proc := ntdll.NewProc("RtlGetNtVersionNumbers")
	if err := proc.Find(); err != nil {
		return ""
	}
	var major, minor, build uint32
	_, _, _ = proc.Call(
		uintptr(unsafe.Pointer(&major)),
		uintptr(unsafe.Pointer(&minor)),
		uintptr(unsafe.Pointer(&build)),
	)
	if major == 0 {
		return ""
	}
	// RtlGetNtVersionNumbers places retail/checked flags in the upper bits; low 16 bits hold the build number.
	return fmt.Sprintf("%d.%d.%d", major, minor, build&0xFFFF)
}
