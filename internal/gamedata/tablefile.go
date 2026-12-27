package gamedata

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
)

// RawTable is a table's file as Table reads it: its bytes (trimmed) and the
// path they came from, the file a change of the table has to replace. A
// back-office edit of a table works on these bytes, so the rows and the
// fields it doesn't know stay as they are.
func RawTable(name string) (raw []byte, path string, err error) {
	return fileAt(name)
}

// ServerStatePath is where the back-office keeps the state it writes next to
// the tables (<data dir>/<region>/server/<name>). The data dir ignores the
// dot files of that directory.
func ServerStatePath(name string) string {
	return filepath.Join(RegionDir(), "server", name)
}

// tempSeq tells apart the temporary files of writes running at once.
var tempSeq atomic.Uint64

// WriteFileAtomic replaces path with data: the data goes to a temporary file
// of the same directory, is flushed, and only then renamed over path, so a
// failed write leaves the old file as it was and a reader never sees half of
// the new one. The directory is created when it is missing.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	temp := filepath.Join(dir, fmt.Sprintf(".%s.%d-%d.tmp", filepath.Base(path), os.Getpid(), tempSeq.Add(1)))
	file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temp, path)
	}
	if err != nil {
		os.Remove(temp)
		return err
	}
	return nil
}
