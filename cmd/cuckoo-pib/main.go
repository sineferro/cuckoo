// SPDX-License-Identifier: Apache-2.0

// Command cuckoo-pib tells the kernel's module pib, in a virtual machine, which InfiniBand cards to make.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/sineferro/libhootl/cli/exitcode"
	"github.com/sineferro/libhootl/cli/program"
	"github.com/spf13/cobra"

	"github.com/sineferro/cuckoo/internal/guest"
)

// stamped is the version, set by the linker: go build -ldflags "-X main.stamped=..."
var stamped string

func main() { os.Exit(program.Main(commands(), stamped)) }

func commands() *cobra.Command {
	return program.New("cuckoo-pib", "Tell the kernel's module pib which InfiniBand cards to make",
		`Cuckoo-pib tells the kernel's module pib, which is in the same package, which InfiniBand cards to make in this virtual
machine. The unit cuckoo-pib runs it.`,
		program.Exits(optionsCommand(),
			program.Exit{Code: exitcode.Usage,
				Text: "usage error: a bad flag, or a file that is not there, is broken or names no switch"},
			program.Exit{Code: exitcode.Refused, Text: "refused: the kernel has a device by the name of a card"}))
}

// ended gives an error of a file its code.
func ended(err error) error {
	if errors.Is(err, guest.ErrTaken) {
		return exitcode.Refused.Of(err)
	}
	return exitcode.Usage.Of(err)
}

func optionsCommand() *cobra.Command {
	var file string
	cmd := &cobra.Command{Use: "options", Short: "Print the options by which the kernel's module pib makes the cards of a file",
		Args: cobra.NoArgs,
		Long: `Print the options by which the kernel's module pib makes the InfiniBand cards of a file, on one line for modprobe.
A file that names no switch is refused, and so is a card by a name that the kernel has a device by, as that may be a
real card.`}
	cmd.Flags().StringVar(&file, "cards", "", "the `file` that has the cards (required)")
	if err := cmd.MarkFlagRequired("cards"); err != nil {
		panic(err)
	}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		options, err := guest.DriverOptions(file, "/sys")
		if err != nil {
			return ended(err)
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), options)
		return err
	}
	return cmd
}
