package provider

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/types"
)

// exe.dev sizes are binary: `20GB` is 20 GiB, and `ls --json` reports
// 26843545600 bytes for a 25GB disk. A bare number is GB.
const (
	kib = int64(1) << 10
	mib = int64(1) << 20
	gib = int64(1) << 30
	tib = int64(1) << 40
)

// parseSize parses a size such as `20`, `20G`, `20GB`, `20GiB` or `512MB`
// into bytes. Units are case-insensitive.
func parseSize(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	i := strings.IndexFunc(s, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })
	num, unit := s, ""
	if i >= 0 {
		num, unit = s[:i], strings.ToUpper(strings.TrimSpace(s[i:]))
	}
	n, err := strconv.ParseFloat(num, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	var mult int64
	switch unit {
	case "", "G", "GB", "GIB":
		mult = gib
	case "T", "TB", "TIB":
		mult = tib
	case "M", "MB", "MIB":
		mult = mib
	case "K", "KB", "KIB":
		mult = kib
	case "B":
		mult = 1
	default:
		return 0, false
	}
	return int64(n * float64(mult)), true
}

// formatSize gives bytes in the largest whole unit, as `25GB` or `512MB`.
func formatSize(b int64) string {
	switch {
	case b >= gib && b%gib == 0:
		return fmt.Sprintf("%dGB", b/gib)
	case b >= mib && b%mib == 0:
		return fmt.Sprintf("%dMB", b/mib)
	default:
		return fmt.Sprintf("%dB", b)
	}
}

// sizeValue gives the size attribute for a reported byte count. The prior
// value is kept when it names the same size, so `25G` in the config isn't
// rewritten as `25GB`. A count of 0 means not reported, and keeps the prior.
func sizeValue(prior types.String, bytes int64) types.String {
	if bytes <= 0 {
		if prior.IsUnknown() {
			return types.StringNull()
		}
		return prior
	}
	if b, ok := parseSize(knownString(prior)); ok && b == bytes {
		return prior
	}
	return types.StringValue(formatSize(bytes))
}
