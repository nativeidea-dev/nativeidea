package workspace

import (
	"bufio"
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

type TerminalCommandResult struct {
	Duration time.Duration
	ExitCode int
}

type TerminalIntegration struct {
	Command, Env []string
	events       *os.File
	directory    string
}

func (s *TerminalIntegration) Close() {
	_ = s.events.Close()
	_ = os.RemoveAll(s.directory)
}

func (s *TerminalIntegration) ReadCommands(ctx context.Context, begin func(), receive func(TerminalCommandResult)) {
	stop := context.AfterFunc(ctx, func() { _ = s.events.Close() })
	defer stop()
	reader := bufio.NewReaderSize(s.events, 128)
	var started time.Time
	var oversized bool
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			oversized = true
			continue
		}
		if err != nil || ctx.Err() != nil {
			return
		}
		if oversized {
			oversized = false
			continue
		}
		event, status, _ := strings.Cut(strings.TrimSpace(string(line)), " ")
		switch event {
		case "C":
			started = time.Now()
			begin()
		case "D":
			if !started.IsZero() {
				duration := time.Since(started)
				started = time.Time{}
				if code, err := strconv.Atoi(status); err == nil && code >= 0 && code <= 255 {
					receive(TerminalCommandResult{Duration: duration, ExitCode: code})
				}
			}
		}
	}
}
