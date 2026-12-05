//go:build windows

package cloud

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows/registry"
)

// RegisterURLScheme registers the lapwing:// custom URL scheme in HKCU (no admin required).
func RegisterURLScheme() error {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return err
	}
	baseKey, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+DeepLinkScheme, registry.SET_VALUE)
	if err != nil {
		return err
	}
	_ = baseKey.SetStringValue("", "URL:Lapwing Protocol")
	_ = baseKey.SetStringValue("URL Protocol", "")
	_ = baseKey.Close()

	cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+DeepLinkScheme+`\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer cmdKey.Close()
	return cmdKey.SetStringValue("", fmt.Sprintf(`"%s" "%%1"`, exe))
}
