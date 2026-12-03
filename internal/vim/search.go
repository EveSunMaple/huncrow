package vim

import (
	"context"
	"iter"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	NotFound MessageCode = "NotFound"
	Canceled MessageCode = "Canceled"
)

// SearchRequest describes a case-sensitive literal search on one snapshot.
// Origin is a UTF-8 byte offset, and Count is the one-based occurrence to seek.
type SearchRequest struct {
	Query     string
	Direction Direction
	Origin    int
	Count     int
}

// FindLiteral finds the Count-th grapheme-aligned match strictly after or
// before Origin, comparing match starts. It wraps across the document ends.
// A match may start at Origin after wrapping. Canceled errors wrap ctx.Err().
func FindLiteral(ctx context.Context, text Text, q SearchRequest) (Match, error) {
	if err := searchContextError(ctx); err != nil {
		return Match{}, err
	}
	if q.Query == "" || strings.ContainsAny(q.Query, "\r\n") || !utf8.ValidString(q.Query) {
		return Match{}, commandError(UnsupportedArgument, q.Query)
	}
	if q.Direction != Forward && q.Direction != Backward {
		return Match{}, commandError(UnsupportedArgument, "direction")
	}
	if q.Origin < 0 || q.Origin > text.Len() {
		return Match{}, commandError(UnsupportedArgument, "origin")
	}
	if q.Count < 1 {
		return Match{}, commandError(UnsupportedArgument, "count")
	}

	var starts []int
	for match, err := range searchCycle(ctx, text, q) {
		if err != nil {
			return Match{}, err
		}
		if len(starts) == q.Count-1 {
			return match, nil
		}
		starts = append(starts, match.Start)
	}
	if err := searchContextError(ctx); err != nil {
		return Match{}, err
	}
	if len(starts) == 0 {
		return Match{}, commandError(NotFound, q.Query)
	}
	// A complete cycle has the same hit order on every subsequent lap.
	start := starts[(q.Count-1)%len(starts)]
	return Match{Start: start, End: start + len(q.Query), Wrapped: true}, nil
}

func searchContextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		failure := commandError(Canceled)
		failure.cause = err
		return failure
	}
	return nil
}

// searchCycle yields matches until the traversal returns to its starting point.
// The origin line is visited in two parts, split by the match start offset.
func searchCycle(ctx context.Context, text Text, q SearchRequest) iter.Seq2[Match, error] {
	return func(yield func(Match, error) bool) {
		lineCount := text.LineCount()
		if lineCount == 0 {
			return
		}
		originLine := text.LineOf(q.Origin)
		step := 1
		if q.Direction == Backward {
			step = -1
		}
		for line, wrapped := originLine, false; ; {
			if err := searchContextError(ctx); err != nil {
				yield(Match{}, err)
				return
			}
			start := text.LineStart(line)
			lineText := text.Slice(start, text.LineEnd(line))
			starts := Span{End: max(0, len(lineText)-len(q.Query)+1)}
			if line == originLine {
				cut := q.Origin - start
				if q.Direction == Forward {
					cut++
				}
				if (q.Direction == Forward) != wrapped {
					starts.Start = min(starts.End, cut)
				} else {
					starts.End = min(starts.End, cut)
				}
			}
			for offset, err := range literalLineMatches(ctx, lineText, starts, q) {
				if err != nil {
					yield(Match{}, err)
					return
				}
				match := Match{Start: start + offset, End: start + offset + len(q.Query), Wrapped: wrapped}
				if !yield(match, nil) {
					return
				}
			}
			if wrapped && line == originLine {
				return
			}
			line += step
			if line == lineCount {
				line, wrapped = 0, true
			}
			if line < 0 {
				line, wrapped = lineCount-1, true
			}
		}
	}
}

func literalLineMatches(ctx context.Context, line string, starts Span, q SearchRequest) iter.Seq2[int, error] {
	return func(yield func(int, error) bool) {
		var boundaries []int
		index := strings.Index
		if q.Direction == Backward {
			index = strings.LastIndex
		}
		if err := searchContextError(ctx); err != nil {
			yield(0, err)
			return
		}
		for starts.Start < starts.End {
			segment := line[starts.Start : starts.End+len(q.Query)-1]
			relative := index(segment, q.Query)
			if err := searchContextError(ctx); err != nil {
				yield(0, err)
				return
			}
			if relative < 0 {
				return
			}
			offset := starts.Start + relative
			if boundaries == nil {
				var err error
				boundaries, err = graphemeBoundaries(line)
				if err == nil {
					err = searchContextError(ctx)
				}
				if err != nil {
					yield(0, err)
					return
				}
			}
			// Advance by start position so overlapping occurrences stay eligible.
			if q.Direction == Forward {
				starts.Start = offset + 1
			} else {
				starts.End = offset
			}
			_, alignedStart := slices.BinarySearch(boundaries, offset)
			_, alignedEnd := slices.BinarySearch(boundaries, offset+len(q.Query))
			if alignedStart && alignedEnd && !yield(offset, nil) {
				return
			}
		}
	}
}
