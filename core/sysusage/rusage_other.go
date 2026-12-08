//go:build !unix

package sysusage

// processCPUSeconds is unknown on this platform: CPU use reads as 0.
func processCPUSeconds() float64 { return 0 }
