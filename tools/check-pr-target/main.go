// Command check-pr-target enforces Maldrek's rolling release PR target-branch policy.
package main

import "os"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}
