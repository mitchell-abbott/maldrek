// Package version provides the build-time version metadata for maldrek.
package version

// Version is the semantic version of maldrek, overrideable at link time via:
//
//	-ldflags "-X github.com/mitchell-abbott/maldrek/v3/internal/version.Version=1.0.0"
var Version = "3.0.0"

// Formatted returns the canonical CLI version banner.
func Formatted() string {
	return "maldrek " + Version
}
