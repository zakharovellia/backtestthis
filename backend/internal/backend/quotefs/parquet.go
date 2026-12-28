package quotefs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/zstd"
)

// zstdCodec is the compression every partition file uses.
var zstdCodec = &zstd.Codec{Level: zstd.SpeedDefault}

// readRows reads every row of one partition file. A missing file is reported
// as os.ErrNotExist so callers can treat it as "no partition yet".
func readRows(path string) ([]row, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("quotefs: stat %s: %w", path, err)
	}
	pf, err := parquet.OpenFile(file, info.Size())
	if err != nil {
		return nil, fmt.Errorf("quotefs: открытие %s: %w", path, err)
	}
	reader := parquet.NewGenericReader[row](pf)
	defer reader.Close()
	rows := make([]row, reader.NumRows())
	read := 0
	for read < len(rows) {
		n, err := reader.Read(rows[read:])
		read += n
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("quotefs: чтение %s: %w", path, err)
		}
		if n == 0 {
			break
		}
	}
	return rows[:read], nil
}

// writeFileAtomic writes one partition file: a temporary sibling, fsync, and
// an atomic rename. A reader either opens the previous month file or the new
// one, never a half-written file.
func writeFileAtomic(path string, rows []row) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-"+filepath.Base(path)+"-*")
	if err != nil {
		return fmt.Errorf("quotefs: временный файл в %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	writer := parquet.NewGenericWriter[row](tmp, parquet.Compression(zstdCodec))
	if _, err := writer.Write(rows); err != nil {
		_ = writer.Close()
		_ = tmp.Close()
		return fmt.Errorf("quotefs: запись %s: %w", path, err)
	}
	if err := writer.Close(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("quotefs: закрытие %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("quotefs: fsync %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("quotefs: закрытие %s: %w", path, err)
	}
	// The readers of the partitions (backend, runtimes) run as unprivileged
	// users while maintenance writes as its own uid: the file must be world
	// readable.
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return fmt.Errorf("quotefs: права %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("quotefs: публикация %s: %w", path, err)
	}
	tmpName = ""
	return nil
}
