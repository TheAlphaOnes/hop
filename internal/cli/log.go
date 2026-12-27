//go:build linux || darwin

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/TheAlphaOnes/hop/internal/audit"
	"github.com/TheAlphaOnes/hop/internal/proto"
)

func showEntry(line []byte, asJSON bool) {
	var e audit.Entry
	switch err := json.Unmarshal(line, &e); {
	case err != nil:
		fmt.Fprintln(os.Stderr, "(a line that can't be read)")
	case asJSON:
		os.Stdout.Write(line)
	default:
		fmt.Printf("%s  %q  %q  %s  %q\n", e.Time.Local().Format("2006-01-02 15:04:05"), e.Peer, e.Op, strconv.QuoteToGraphic(e.Detail), e.Outcome)
	}
}

// showLog shows the last entries, or all if last is 0, and then waits for new ones.
func showLog(ctx context.Context, last int, following, asJSON bool) error {
	f, err := os.Open(audit.LogPath())
	for ; following && errors.Is(err, os.ErrNotExist); f, err = os.Open(audit.LogPath()) {
		if !pause(ctx) {
			return nil
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var kept [][]byte // the last ones, until the end is reached
	for ended := false; ; {
		line, err := proto.ReadLine(r)
		switch {
		case err == nil && (ended || last == 0):
			showEntry(line, asJSON)
		case err == nil:
			if kept = append(kept, line); len(kept) > last {
				kept = kept[1:]
			}
		case errors.Is(err, io.EOF):
			for _, line := range kept {
				showEntry(line, asJSON)
			}
			kept, ended = nil, true
			if !following || !pause(ctx) {
				return nil
			}
		default:
			return err
		}
	}
}

func pause(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(300 * time.Millisecond):
		return true
	}
}

func logCommand() *cobra.Command {
	var last int
	var following, asJSON bool
	c := &cobra.Command{Use: "log", Aliases: []string{"audit"}, Short: "Show what agents did here", Args: cobra.NoArgs,
		Long:    "Show what agents did here: who asked, what for, and how it ended.\nFor the output of a job, see `hop logs`.",
		Example: "  hop log -n 20\n  hop log -f                 stay, and show what comes",
		RunE:    func(cmd *cobra.Command, _ []string) error { return showLog(cmd.Context(), last, following, asJSON) }}
	c.Flags().IntVarP(&last, "last", "n", 0, "only the last ones (0: all)")
	c.Flags().BoolVarP(&following, "follow", "f", false, "stay, and show what comes")
	c.Flags().BoolVar(&asJSON, "json", false, "print one JSON object on each line, for programs")
	return c
}
