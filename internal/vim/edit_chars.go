package vim

import (
	"strings"
	"unicode"
)

func (text *targetText) planTransform(op EditRequest) (EditPlan, error) {
	replace := op.Edit == EditReplaceChar
	if replace && !printableGrapheme(op.CharArg) {
		return EditPlan{}, commandError(UnsupportedArgument, op.CharArg)
	}
	span := op.Target.Span
	if isVisual(op.Mode) {
		return text.planVisualTransform(op)
	}
	origin, err := text.point(span.Start)
	if err != nil {
		return EditPlan{}, err
	}
	remaining := origin.line.count() - origin.index
	count := max(1, op.Count)
	if replace && count > remaining {
		return EditPlan{}, commandError(NoMatch)
	}
	count = min(count, remaining)
	span.End = origin.line.start + origin.line.bounds[origin.index+count]
	if replace {
		if err := checkRepeatedEdit(count, len(op.CharArg)); err != nil {
			return EditPlan{}, err
		}
		if err := text.checkEditLength(span, count*len(op.CharArg)); err != nil {
			return EditPlan{}, err
		}
		replacement := strings.Repeat(op.CharArg, count)
		return text.normalChange(span, replacement, len(replacement)-len(op.CharArg))
	}
	replacement := toggleCase(text.Slice(span.Start, span.End))
	if err := text.checkEditLength(span, len(replacement)); err != nil {
		return EditPlan{}, err
	}
	return text.normalChange(span, replacement, len(replacement))
}

func (text *targetText) planVisualTransform(op EditRequest) (EditPlan, error) {
	span := op.Target.Span
	content := text.Slice(span.Start, span.End)
	if op.Edit == EditReplaceChar {
		replacement, err := replaceClusters(content, op.CharArg)
		if err != nil {
			return EditPlan{}, err
		}
		if err := text.checkEditLength(span, len(replacement)); err != nil {
			return EditPlan{}, err
		}
		return text.normalChange(span, replacement, 0)
	}
	head := visualStart(op.Target) - span.Start
	if head < 0 || head > len(content) {
		return EditPlan{}, commandError(InvalidRange)
	}
	before, after := toggleCase(content[:head]), toggleCase(content[head:])
	if err := text.checkEditLength(span, len(before)+len(after)); err != nil {
		return EditPlan{}, err
	}
	return text.normalChange(span, before+after, len(before))
}

func replaceClusters(content, value string) (string, error) {
	var result strings.Builder
	for rest := content; ; {
		line, next, hasLF := strings.Cut(rest, "\n")
		bounds, err := graphemeBoundaries(line)
		if err != nil {
			return "", err
		}
		available := maxEditBytes - result.Len()
		if hasLF {
			available--
		}
		count := len(bounds) - 1
		if available < 0 || count > available/len(value) {
			return "", commandError(EditTooLarge)
		}
		result.WriteString(strings.Repeat(value, count))
		if !hasLF {
			return result.String(), nil
		}
		result.WriteByte('\n')
		rest = next
	}
}

func toggleCase(text string) string {
	return strings.Map(func(r rune) rune {
		if lower := unicode.ToLower(r); lower != r {
			return lower
		}
		return unicode.ToUpper(r)
	}, text)
}
