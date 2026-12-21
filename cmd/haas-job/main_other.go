//go:build !linux

// Command haas-job supervises one background job inside a Linux container.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "haas-job runs only on linux")
	os.Exit(1)
}
