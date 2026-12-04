package gitx

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	draftMessageLimit  = 2048
	draftMessageMarker = "[message truncated]"
)

func (r *Repo) draftExamples(ctx context.Context, head string, budget int) ([]string, error) {
	limit := min(budget, draftMessageLimit)
	var messages []draftField
	err := r.readDraft(ctx, func(in *bufio.Reader) error {
		for range 2 {
			message, err := readDraftMessage(in, limit)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if message.text != "" || message.clipped {
				messages = append(messages, message)
			}
		}
		_, err := io.Copy(io.Discard, in)
		return err
	}, "log", "-n", "2", "--no-show-signature", "--encoding=UTF-8", "--format=format:%B%x00", head, "--")
	if err != nil {
		return nil, err
	}
	var examples []string
	if len(messages) == 2 {
		budget -= 2 // Blank line between examples.
		first := min(draftMessageLimit, budget-min(draftMessageSize(messages[1]), budget/2))
		examples = append(examples, limitDraftMessage(messages[0], first))
		budget -= len(examples[0])
		messages = messages[1:]
	}
	if len(messages) != 0 {
		examples = append(examples, limitDraftMessage(messages[0], min(draftMessageLimit, budget)))
	}
	return examples, nil
}

func draftMessageSize(message draftField) int {
	if message.clipped {
		return draftMessageLimit
	}
	return len(message.text)
}

func limitDraftMessage(message draftField, limit int) string {
	if !message.clipped && len(message.text) <= limit {
		return message.text
	}
	prefix := strings.TrimSpace(draftLinePrefix(message.text, limit-len(draftMessageMarker)-1))
	if prefix == "" {
		return draftMessageMarker
	}
	return prefix + "\n" + draftMessageMarker
}

func readDraftMessage(in *bufio.Reader, limit int) (draftField, error) {
	var prefix strings.Builder
	var written, lastContent int
	for {
		char, _, err := in.ReadRune()
		if err != nil {
			if errors.Is(err, io.EOF) && written != 0 {
				err = io.ErrUnexpectedEOF
			}
			return draftField{}, err
		}
		if char == 0 {
			return draftField{prefix.String()[:min(lastContent, prefix.Len())], lastContent > prefix.Len(), false}, nil
		}
		if char == '\r' {
			if next, _ := in.Peek(1); len(next) == 1 && next[0] == '\n' {
				continue
			}
		}
		space := unicode.IsSpace(char)
		if space && written == 0 {
			continue
		}
		written = min(limit+1, written+utf8.RuneLen(char))
		if written <= limit {
			prefix.WriteRune(char)
		}
		if !space {
			lastContent = written
		}
	}
}
