package vim

var motions = map[string]Motion{
	"h": MotionLeft, "j": MotionDown, "k": MotionUp, "l": MotionRight,
	"w": MotionWord, "b": MotionBackWord, "e": MotionEndWord,
	"0": MotionLineStart, "^": MotionFirstNonBlank, "$": MotionLineEnd,
}

var operators = map[string]Operator{"d": OperatorDelete, "c": OperatorChange, "y": OperatorYank}

var insertMotions = map[string]Motion{
	"i": MotionInsertBefore, "a": MotionInsertAfter, "I": MotionFirstNonBlank, "A": MotionInsertEnd,
}

var controlRequests = map[KeyKind]Request{
	KeyRedo:     {Kind: RequestHistory, History: HistoryRedo},
	KeyHalfDown: {Kind: RequestMove, Motion: MotionHalfDown},
	KeyHalfUp:   {Kind: RequestMove, Motion: MotionHalfUp},
}

func (s *Session) feedNonMotion(token string) (Request, bool) {
	switch token {
	case "g":
		return s.waitFor(token, AwaitingSecondG)
	case "G":
		return s.move(Request{Motion: MotionLastLine})
	case "%":
		if s.pending.countValue() != 0 {
			return s.reject(UnsupportedCount, s.pending.keys+token)
		}
		return s.move(Request{Motion: MotionMatchPair})
	case "f", "F", "t", "T":
		s.pending.find = CharFind{Direction: Forward, Till: token == "t" || token == "T"}
		if token == "F" || token == "T" {
			s.pending.find.Direction = Backward
		}
		return s.waitFor(token, AwaitingFindChar)
	case ";", ",":
		return s.repeatFind(token)
	}
	if s.pending.operator != OperatorNone {
		return s.feedOperatorTail(token)
	}
	if operator, ok := operators[token]; ok {
		s.pending.operator = operator
		if s.mode != Normal {
			return s.move(Request{})
		}
		s.pending.operatorCount, s.pending.count = s.pending.count, 0
		return s.waitFor(token, AwaitingMotion)
	}
	return s.feedStandalone(token)
}

func (s *Session) feedOperatorTail(token string) (Request, bool) {
	if operators[token] == s.pending.operator {
		return s.move(Request{Motion: MotionWholeLine})
	}
	switch token {
	case "i":
		s.pending.object = ObjectInnerWord
	case "a":
		s.pending.object = ObjectAroundWord
	default:
		return s.reject(UnknownCommand, s.pending.keys+token)
	}
	return s.waitFor(token, AwaitingObject)
}

func (s *Session) move(req Request) (Request, bool) {
	req.Kind = RequestMove
	if s.pending.operator != OperatorNone {
		req.Kind = RequestEdit
		req.Operator = s.pending.operator
		if req.Operator == OperatorChange {
			req.TargetMode = Insert
		}
	}
	return s.complete(req)
}

func (s *Session) repeatFind(token string) (Request, bool) {
	find := s.charFind
	if find.Char == "" {
		return s.reject(NoPreviousCharFind)
	}
	if token == "," {
		find.Direction = reverse(find.Direction)
	}
	return s.move(Request{Motion: MotionRepeatFind, CharArg: find.Char, Direction: find.Direction, Till: find.Till})
}

func (s *Session) feedStandalone(token string) (Request, bool) {
	switch token {
	case "v":
		return s.selectMode(token, Visual)
	case "V":
		return s.selectMode(token, VisualLine)
	case "r":
		return s.waitFor(token, AwaitingReplaceChar)
	case "J":
		return s.complete(Request{Kind: RequestEdit, Edit: EditJoin})
	case "~":
		return s.complete(Request{Kind: RequestEdit, Edit: EditToggleCase})
	case "/":
		return s.openPrompt(PromptForward)
	case "?":
		return s.openPrompt(PromptBackward)
	case "n", "N":
		return s.repeatSearch(token)
	}
	if s.mode == Normal {
		return s.feedNormal(token)
	}
	return s.reject(UnknownCommand, s.pending.keys+token)
}

func (s *Session) feedNormal(token string) (Request, bool) {
	if motion, ok := insertMotions[token]; ok {
		return s.uncounted(token, Request{Kind: RequestMode, TargetMode: Insert, Motion: motion})
	}
	switch token {
	case "o":
		return s.uncounted(token, Request{Kind: RequestEdit, TargetMode: Insert, Edit: EditOpenBelow})
	case "O":
		return s.uncounted(token, Request{Kind: RequestEdit, TargetMode: Insert, Edit: EditOpenAbove})
	case "x":
		return s.complete(Request{Kind: RequestEdit, Edit: EditDeleteChar})
	case "p":
		return s.complete(Request{Kind: RequestEdit, Edit: EditPutAfter})
	case "P":
		return s.complete(Request{Kind: RequestEdit, Edit: EditPutBefore})
	case "u":
		return s.complete(Request{Kind: RequestHistory, History: HistoryUndo})
	case ":":
		return s.openPrompt(PromptEx)
	default:
		return s.reject(UnknownCommand, s.pending.keys+token)
	}
}

func (s *Session) selectMode(token string, target Mode) (Request, bool) {
	if target == s.mode {
		target = Normal
	}
	return s.uncounted(token, Request{Kind: RequestSelect, TargetMode: target})
}

func (s *Session) uncounted(token string, req Request) (Request, bool) {
	if s.pending.countValue() != 0 {
		return s.reject(UnsupportedCount, s.pending.keys+token)
	}
	return s.complete(req)
}

func (s *Session) repeatSearch(token string) (Request, bool) {
	if s.lastQuery == "" {
		return s.reject(NoPreviousSearch)
	}
	direction := s.lastDirection
	if token == "N" {
		direction = reverse(direction)
	}
	return s.startSearch(PromptNone, s.lastQuery, direction)
}
