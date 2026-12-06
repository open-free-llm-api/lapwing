//go:build !darwin && !linux && !windows

package telemetry

func platformOSVersion() string {
	return ""
}
