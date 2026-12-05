//go:build !windows

package cloud

// RegisterURLScheme is a no-op on macOS and Linux where Info.plist and .desktop files register lapwing://.
func RegisterURLScheme() error {
	return nil
}
