package main

import (
	"fmt"
	"io"

	"github.com/iamcheyan/hoshi/internal/theme"
)

const themeUsage = `Usage: hoshi theme list [--source builtin|custom|nvim]
       hoshi theme refresh [nvim:<scheme>]
       hoshi theme clear-cache [nvim:<scheme>]`

func runTheme(args []string, out, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, themeUsage)
		return 0
	}
	switch args[0] {
	case "list":
		filter := ""
		if len(args) == 3 && args[1] == "--source" && (args[2] == "nvim" || args[2] == "builtin" || args[2] == "custom") {
			filter = args[2]
		} else if len(args) != 1 {
			break
		}
		theme.DiscoverNeovim()
		for _, name := range theme.Available() {
			if src := theme.Source(name); filter == "" || filter == src {
				fmt.Fprintf(out, "%s\t%s\n", name, src)
			}
		}
		return 0
	case "refresh", "clear-cache":
		if len(args) > 2 || (len(args) == 2 && args[1] == "") {
			break
		}
		name := ""
		if len(args) == 2 {
			name = args[1]
		}
		clear := args[0] == "clear-cache"
		if !clear {
			theme.DiscoverNeovim()
		}
		n, err := theme.UpdateCache(clear, name)
		fmt.Fprintf(out, "%s: %d Neovim cache entries processed\n", args[0], n)
		if err != nil {
			fmt.Fprintln(stderr, clean(err.Error()))
			return 1
		}
		return 0
	}
	fmt.Fprintln(stderr, themeUsage)
	return 2
}
