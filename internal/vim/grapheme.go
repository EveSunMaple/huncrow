package vim

import "github.com/go-text/typesetting/segmenter"

// graphemeBoundaries returns the UTF-8 byte boundaries of a logical line,
// including 0 and the line length. Invalid UTF-8 is reported by the segmenter.
func graphemeBoundaries(line string) ([]int, error) {
	var seg segmenter.Segmenter
	if err := seg.InitWithString(line); err != nil {
		return nil, err
	}
	boundaries := []int{0}
	iter := seg.GraphemeIterator()
	for iter.Next() {
		cluster := iter.Grapheme()
		boundaries = append(boundaries, cluster.OffsetInBytes+cluster.LengthInBytes)
	}
	return boundaries, nil
}
