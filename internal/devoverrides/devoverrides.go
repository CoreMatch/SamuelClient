// Package devoverrides allows isolated development binaries to target local
// services. Release binaries ignore every override.
package devoverrides

import (
	"os"
	"strings"
)

// URL returns the environment override only for the development channel.
func URL(channel, envName, fallback string) string {
	if channel != "development" {
		return fallback
	}
	if value := strings.TrimSpace(os.Getenv(envName)); value != "" {
		return strings.TrimRight(value, "/")
	}
	return fallback
}
