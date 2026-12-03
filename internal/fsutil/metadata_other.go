//go:build !darwin && !linux && !windows

package fsutil

import (
	"errors"
	"io/fs"
	"os"
)

func openAtomicRegular(path string) (*os.File, error) { return os.Open(path) }

func createAtomicStage(dir string, _ atomicOriginal, _ fs.FileMode) (*os.File, func() error, error) {
	temp, err := os.CreateTemp(dir, ".fsutil-write-*")
	if err != nil {
		return nil, nil, err
	}
	return temp, func() error { return removeAtomicStage(temp.Name()) }, nil
}

func finishAtomicMetadata(file *os.File, source atomicOriginal, mode fs.FileMode) error {
	if source.file != nil {
		return errors.ErrUnsupported
	}
	return file.Chmod(mode)
}

func atomicMetadataVersion(file *os.File, info fs.FileInfo) ([2]int64, error) {
	return [2]int64{}, nil
}
