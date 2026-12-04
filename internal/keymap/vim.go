package keymap

// VimControlCommand is a control key reserved by a focused Vim command mode.
type VimControlCommand uint8

const (
	VimRedo VimControlCommand = iota + 1
	VimHalfDown
	VimHalfUp
)

var vimControls = map[Key]VimControlCommand{
	{Mods: Ctrl, Code: "r"}: VimRedo,
	{Mods: Ctrl, Code: "d"}: VimHalfDown,
	{Mods: Ctrl, Code: "u"}: VimHalfUp,
}

// VimControl looks up exact Control bindings independently of app keymaps.
func VimControl(key Key) (VimControlCommand, bool) {
	command, ok := vimControls[key]
	return command, ok
}
