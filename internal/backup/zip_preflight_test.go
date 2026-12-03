package backup

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestBackupPreflightCountsActualDirectoryRecords(t *testing.T) {
	for _, mode := range []string{"ordinary", "underreported", "truncated-record", "ambiguous-comment"} {
		t.Run(mode, func(t *testing.T) {
			var buffer bytes.Buffer
			writer := zip.NewWriter(&buffer)
			if mode == "ambiguous-comment" {
				comment := make([]byte, 25)
				binary.LittleEndian.PutUint32(comment, 0x06054b50)
				if err := writer.SetComment(string(comment)); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range []string{"manifest.json", "data/config.json"} {
				if _, err := writer.Create(name); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			payload := buffer.Bytes()
			if mode == "underreported" {
				footer := payload[len(payload)-22:]
				binary.LittleEndian.PutUint16(footer[8:10], 1)
				binary.LittleEndian.PutUint16(footer[10:12], 1)
			}
			if mode == "truncated-record" {
				start := int(binary.LittleEndian.Uint32(payload[len(payload)-6:]))
				binary.LittleEndian.PutUint16(payload[start+30:start+32], 0xffff)
			}
			path := filepath.Join(t.TempDir(), "backup.zip")
			if err := os.WriteFile(path, payload, 0600); err != nil {
				t.Fatal(err)
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			count, err := preflightZIP(file, int64(len(payload)))
			if mode == "ordinary" {
				if err != nil || count != 2 {
					t.Fatal("ordinary backup directory rejected", count, err)
				}
			} else if err == nil {
				t.Fatal("inconsistent backup directory reached the allocating parser")
			}
		})
	}
}
