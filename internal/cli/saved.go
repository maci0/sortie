package cli

import (
	"github.com/maci0/sortie/internal/textbound"
	"io"
	"path/filepath"
	"strconv"
)

func (a *App) savedLog(id, lines string) error {
	f, err := textbound.OpenNoFollowRegular(filepath.Join(a.Store.Dir, "logs", id+".log"))
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	start := int64(0)
	if lines != "+1" {
		n, err := strconv.ParseUint(lines, 10, 64)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		var buf [32768]byte
		for end := size; end > 0 && n > 0; {
			base := max(0, end-int64(len(buf)))
			if _, err = f.ReadAt(buf[:end-base], base); err != nil {
				return err
			}
			for i := end - 1; i >= base; i-- {
				if buf[i-base] == '\n' && i != size-1 {
					n--
					if n == 0 {
						start = i + 1
						break
					}
				}
			}
			end = base
		}
	}
	_, err = io.Copy(a.Out, io.NewSectionReader(f, start, size-start))
	return err
}
