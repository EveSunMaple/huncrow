// Package vim defines the command language and state of a single editor view.
package vim

// Text is an immutable snapshot. Offsets are UTF-8 byte positions and line
// numbers are zero-based. LineEnd excludes the line break, and Slice is half-open.
type Text interface {
	Version() uint64
	Len() int
	LineCount() int
	LineOf(offset int) int
	LineStart(line int) int
	LineEnd(line int) int
	Slice(start, end int) string
}

// Selection preserves the direction of the host selection.
type Selection struct{ Anchor, Head int }

// Span holds an ordered, half-open byte range.
type Span struct{ Start, End int }

// BufferID identifies a buffer instance for the lifetime of its snapshots.
// The zero value means that no buffer identity was supplied.
type BufferID uint64

// Frame is one read of the view's buffer, text, selections and Vim write permission.
type Frame struct {
	BufferID       BufferID
	Text           Text
	Primary        Selection
	SelectionCount int
	ReadOnly       bool
}

type Mode uint8

const (
	Normal Mode = iota
	Insert
	Visual
	VisualLine
)

// Key holds committed text or a special key already classified by the host.
// KeyNative represents events that should remain with the host.
type Key struct {
	Kind KeyKind
	Text string
}

type KeyKind uint8

const (
	KeyText KeyKind = iota
	KeyNative
	KeyEscape
	KeyEnter
	KeyBackspace
	KeyDelete
	KeyTab
	KeyLeft
	KeyDown
	KeyUp
	KeyRight
	KeyRedo
	KeyHalfDown
	KeyHalfUp
)

// Request is a complete command for the host. Mode is the originating mode.
// TargetMode is used for mode changes. A complete request defaults to Count 1,
// and HasCount distinguishes an explicitly typed count from that default.
type Request struct {
	Kind       RequestKind
	Mode       Mode
	TargetMode Mode
	Motion     Motion
	Operator   Operator
	Object     Object
	Edit       EditCommand
	History    HistoryCommand
	Count      int
	HasCount   bool
	CharArg    string
	Till       bool
	PromptKind PromptKind
	PromptText string
	Direction  Direction
}

type RequestKind uint8

const (
	RequestNone RequestKind = iota
	RequestMode
	RequestMove
	RequestSelect
	RequestEdit
	RequestHistory
	RequestSearch
	RequestAction // Ex text for the application command parser.
)

type Motion uint8

const (
	MotionNone Motion = iota
	MotionLeft
	MotionDown
	MotionUp
	MotionRight
	MotionWord
	MotionBackWord
	MotionEndWord
	MotionLineStart
	MotionFirstNonBlank
	MotionLineEnd
	MotionFirstLine
	MotionLastLine
	MotionWholeLine // Repeated operator, such as dd.
	MotionFind
	MotionRepeatFind
	MotionMatchPair
	MotionHalfDown
	MotionHalfUp
	MotionInsertBefore
	MotionInsertAfter
	MotionInsertEnd
	MotionExitInsert
)

type Operator uint8

const (
	OperatorNone Operator = iota
	OperatorDelete
	OperatorChange
	OperatorYank
)

type Object uint8

const (
	ObjectNone Object = iota
	ObjectInnerWord
	ObjectAroundWord
)

type EditCommand uint8

const (
	EditNone EditCommand = iota
	EditDeleteChar
	EditPutAfter
	EditPutBefore
	EditReplaceChar
	EditJoin
	EditToggleCase
	EditOpenBelow
	EditOpenAbove
)

type HistoryCommand uint8

const (
	HistoryNone HistoryCommand = iota
	HistoryUndo
	HistoryRedo
)

type Awaiting uint8

const (
	AwaitingNone Awaiting = iota
	AwaitingMotion
	AwaitingObject
	AwaitingSecondG
	AwaitingFindChar
	AwaitingReplaceChar
)

type PromptKind uint8

const (
	PromptNone PromptKind = iota
	PromptEx
	PromptForward
	PromptBackward
)

type Direction uint8

const (
	DirectionNone Direction = iota
	Forward
	Backward
)

// CursorState tracks the logical Visual endpoints, independently of any
// expanded host selection, and the preferred grapheme column for vertical moves.
type CursorState struct {
	Anchor, Head       int
	PreferredColumn    int
	HasPreferredColumn bool
	PreferLineEnd      bool // Retain the line-end goal set by $ across vertical moves.
}

// CharFind records the last explicit f/F/t/T command. The zero value is unset.
type CharFind struct {
	Char      string
	Direction Direction
	Till      bool
}

// Match holds the search hit as an ordered, half-open byte range.
type Match struct {
	Start, End int
	Wrapped    bool
}

type Severity uint8

const (
	SeverityInfo Severity = iota
	SeverityWarning
	SeverityError
)

type MessageCode string

const (
	UnknownCommand      MessageCode = "UnknownCommand"
	UnsupportedCount    MessageCode = "UnsupportedCount"
	CountTooLarge       MessageCode = "CountTooLarge"
	UnsupportedArgument MessageCode = "UnsupportedArgument"
	NoPreviousCharFind  MessageCode = "NoPreviousCharFind"
	NoPreviousSearch    MessageCode = "NoPreviousSearch"
	ReadOnly            MessageCode = "ReadOnly"
	Suspended           MessageCode = "Suspended"
)

// Message carries a code and parameters for the host to localize.
// A mutable message is confined to one goroutine. Goroutines may share it for
// read-only use, including Args, which remains shared in a value copy.
type Message struct {
	Code     MessageCode
	Args     []string
	Severity Severity
}

// Result reports host execution. On success, non-nil fields apply view changes.
// SearchDone finishes a pending search, including failed or canceled searches.
// The caller verifies ownership before delivering asynchronous results.
// A mutable result is confined to one goroutine. Goroutines may share it for
// read-only use when the pointed-to values and Message.Args are also read-only.
type Result struct {
	Success     bool
	Mode        *Mode
	Cursor      *CursorState
	ScrollLines *int
	Message     Message
	SearchDone  bool
	Match       *Match
}

// Status is a snapshot detached from the session and from prior snapshots.
// A mutable snapshot is confined to one goroutine. Goroutines may share it for
// read-only use, including Match and Message.Args, which remain shared in a value copy.
type Status struct {
	Mode          Mode
	PendingKeys   string
	Count         int
	Operator      Operator
	Awaiting      Awaiting
	PromptKind    PromptKind
	PromptText    string
	LastQuery     string
	LastDirection Direction
	Searching     bool
	Match         *Match
	Message       Message
	Cursor        CursorState
	CharFind      CharFind
	ScrollLines   int
}
