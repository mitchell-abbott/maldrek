// Command bump-version performs strict SemVer bumping, consistency checking, and
// changelog release-notes extraction across Maldrek's managed files and any
// repo-stored specialist skills under .maldrek/specialists/.
package main

import "os"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
