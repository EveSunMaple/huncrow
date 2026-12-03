package vim

import (
	"context"
	"math"
	"slices"
	"strings"
)

const (
	NoRegister    MessageCode = "NoRegister"
	InvalidRange  MessageCode = "InvalidRange"
	StaleSnapshot MessageCode = "StaleSnapshot"
	EditTooLarge  MessageCode = "EditTooLarge"
)

type RegisterKind uint8

const (
	RegisterEmpty RegisterKind = iota
	RegisterCharacterwise
	RegisterLinewise
)

// Register is the window's anonymous Vim register. A linewise value contains
// LF between stored lines and needs no terminal LF to identify it as linewise.
type Register struct {
	Kind RegisterKind
	Text string
}

// Change replaces [Start, End) in the given buffer version. After is in the
// resulting text. BeginInsertGroup joins a change operator with its Insert input.
type Change struct {
	BufferID         BufferID
	Version          uint64
	Start, End       int
	Text             string
	After            Selection
	BeginInsertGroup bool
}

// EditRequest combines a parsed edit with its target in the same snapshot.
type EditRequest struct {
	Request
	Target Target
}

// EditPlan describes one edit, a yank, or a no-op. When OpenLine is set, the
// host supplies the resulting caret from its OpenLine operation.
// Plans can be shared across goroutines for read-only use.
type EditPlan struct {
	Change    *Change
	Register  *Register
	Selection Selection
	Mode      Mode
	OpenLine  EditCommand
}

// PlanEdit computes a complete edit without modifying the snapshot or register.
func PlanEdit(frame Frame, op EditRequest, reg Register) (EditPlan, error) {
	if op.Kind != RequestEdit || (op.Operator != OperatorNone && op.Edit != EditNone) {
		return EditPlan{}, commandError(UnknownCommand)
	}
	if frame.ReadOnly && op.Operator != OperatorYank {
		return EditPlan{}, commandError(ReadOnly)
	}
	if frame.Text == nil || frame.Text.LineCount() < 1 {
		return EditPlan{}, commandError(InvalidRange)
	}
	text := &targetText{Text: frame.Text, ctx: context.Background()}
	if err := text.validateEditSpan(op.Target); err != nil {
		return EditPlan{}, err
	}
	plan, err := text.planEdit(frame, op, reg)
	if plan.Change != nil {
		plan.Change.BufferID = frame.BufferID
		plan.Change.BeginInsertGroup = op.Operator == OperatorChange
	}
	return plan, err
}

func (text *targetText) planEdit(frame Frame, op EditRequest, reg Register) (EditPlan, error) {
	switch {
	case op.Operator != OperatorNone || op.Edit == EditDeleteChar:
		return text.planOperator(frame, op)
	case op.Edit == EditPutAfter || op.Edit == EditPutBefore:
		return text.planPut(op, reg)
	case op.Edit == EditJoin:
		return text.planJoin(op)
	case op.Edit == EditReplaceChar || op.Edit == EditToggleCase:
		return text.planTransform(op)
	case op.Edit == EditOpenBelow || op.Edit == EditOpenAbove:
		if op.HasCount || op.Count > 1 {
			return EditPlan{}, commandError(UnsupportedCount)
		}
		return EditPlan{Mode: Insert, OpenLine: op.Edit}, nil
	default:
		return EditPlan{}, commandError(UnknownCommand)
	}
}

func (text *targetText) validateEditSpan(target Target) error {
	span := target.Span
	if span.Start < 0 || span.End < span.Start || span.End > text.Len() {
		return commandError(InvalidRange)
	}
	switch target.Kind {
	case Linewise:
		first, last := text.coveredLines(target)
		if first > last || text.lineSpan(first, last) != span {
			return commandError(InvalidRange)
		}
	case Characterwise:
		for _, offset := range [...]int{span.Start, span.End} {
			edge, err := text.pairEndpoint(offset, false)
			if err != nil {
				return err
			}
			if edge.Start != offset {
				return commandError(InvalidRange)
			}
		}
	default:
		return commandError(InvalidRange)
	}
	return nil
}

func (text *targetText) coveredLines(target Target) (first, last int) {
	span := target.Span
	first, last = text.LineOf(span.Start), text.LineOf(span.End)
	if span.End > span.Start && span.End == text.LineStart(last) && !target.includesFinalEmpty {
		last--
	}
	return first, last
}

func (text *targetText) planOperator(frame Frame, op EditRequest) (EditPlan, error) {
	operator := op.Operator
	if op.Edit == EditDeleteChar {
		operator = OperatorDelete
	}
	if op.Target.Kind == Linewise {
		return text.planLineOperator(frame, op)
	}
	span := op.Target.Span
	reg := &Register{Kind: RegisterCharacterwise, Text: text.Slice(span.Start, span.End)}
	switch operator {
	case OperatorYank:
		point, err := text.pairEndpoint(span.Start, true)
		if err != nil {
			return EditPlan{}, err
		}
		return EditPlan{Register: reg, Selection: caret(point.Start), Mode: Normal}, nil
	case OperatorChange:
		if span.Start == span.End {
			reg = nil
		}
		return text.editPlan(span, "", EditPlan{Register: reg, Selection: caret(span.Start), Mode: Insert}), nil
	case OperatorDelete:
		if span.Start == span.End {
			if isVisual(op.Mode) {
				return EditPlan{Selection: caret(span.Start), Mode: Normal}, nil
			}
			return EditPlan{Selection: frame.Primary, Mode: op.Mode}, nil
		}
		plan, err := text.normalChange(span, "", 0)
		plan.Register = reg
		return plan, err
	default:
		return EditPlan{}, commandError(UnknownCommand)
	}
}

func (text *targetText) editPlan(span Span, replacement string, plan EditPlan) EditPlan {
	// The native buffer drops identical replacements from its history.
	if span.End-span.Start != len(replacement) || text.Slice(span.Start, span.End) != replacement {
		plan.Change = &Change{
			Version: text.Version(), Start: span.Start, End: span.End,
			Text: replacement, After: plan.Selection,
		}
	}
	return plan
}

func caret(offset int) Selection { return Selection{Anchor: offset, Head: offset} }

// normalChange locates the caret in the resulting line. A replacement can
// merge adjacent clusters, and an offset at end of line may need to move left.
func (text *targetText) normalChange(span Span, replacement string, at int) (EditPlan, error) {
	before, after := replacement[:at], replacement[at:]
	start := text.LineStart(text.LineOf(span.Start))
	if lf := strings.LastIndexByte(before, '\n'); lf >= 0 {
		start = span.Start + lf + 1
		before = before[lf+1:]
	} else {
		before = text.Slice(start, span.Start) + before
	}
	if lf := strings.IndexByte(after, '\n'); lf >= 0 {
		after = after[:lf]
	} else {
		after += text.Slice(span.End, text.LineEnd(text.LineOf(span.End)))
	}
	bounds, err := graphemeBoundaries(before + after)
	if err != nil {
		return EditPlan{}, err
	}
	index, found := slices.BinarySearch(bounds, len(before))
	if !found {
		index--
	}
	index = min(index, max(0, len(bounds)-2))
	return text.editPlan(span, replacement, EditPlan{Selection: caret(start + bounds[index]), Mode: Normal}), nil
}

// Bound expanded replacements before allocating their repeated contents.
const maxEditBytes = 64 << 20

func checkRepeatedEdit(count, bytes int) error {
	if bytes > maxEditBytes/count {
		return commandError(EditTooLarge)
	}
	return nil
}

func (text *targetText) checkEditLength(span Span, bytes int) error {
	if bytes > math.MaxInt-(text.Len()-(span.End-span.Start)) {
		return commandError(EditTooLarge)
	}
	return nil
}
