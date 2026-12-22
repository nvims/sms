// Command sms runs the NVIMS Student Management System.
package main

import (
	"fmt"
	"io"
	"os"
)

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run is the testable body of main.
func run(w io.Writer) error {
	_, err := fmt.Fprintln(w, "nvims sms")
	if err != nil {
		return fmt.Errorf("write banner: %w", err)
	}

	return nil
}
