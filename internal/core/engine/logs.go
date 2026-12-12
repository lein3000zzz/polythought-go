package engine

import (
	"fmt"
	"slices"
	"sync"
	"unicode/utf8"

	"github.com/lein3000zzz/polythought-go/internal/core/domain"
)

// maxLogLines is how many lines a node run keeps, as many as code may log in a run.
const maxLogLines = 100

// logLevels are the levels a line may have; any other is kept as log.
var logLevels = []string{"log", "info", "warn", "error"}

// runLogs keeps the lines a node logs in a run, its retries' included: the first
// maxLogLines, then one more. That is the line itself when only one more came, which for
// code is the runtime's own note of the lines it did not keep, or a note of how many.
type runLogs struct {
	mu    sync.Mutex
	lines []domain.LogLine
	more  int
	last  domain.LogLine
}

func (l *runLogs) add(level, text string) {
	if !slices.Contains(logLevels, level) {
		level = "log"
	}

	line := domain.LogLine{Level: level, Text: clip(text, domain.MaxLogText)}

	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.lines) < maxLogLines {
		l.lines = append(l.lines, line)
		return
	}

	l.more++
	l.last = line
}

func (l *runLogs) kept() []domain.LogLine {
	l.mu.Lock()
	defer l.mu.Unlock()

	switch l.more {
	case 0:
		return l.lines
	case 1:
		return append(l.lines, l.last)
	default:
		return append(l.lines, domain.LogLine{Level: "info", Text: fmt.Sprintf("… and %d more lines, not kept", l.more)})
	}
}

// clip cuts text past most characters, marking the cut with an ellipsis.
func clip(text string, most int) string {
	if utf8.RuneCountInString(text) <= most {
		return text
	}

	r := []rune(text)

	return string(r[:most-1]) + "…"
}
