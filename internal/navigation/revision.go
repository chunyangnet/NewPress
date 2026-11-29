package navigation

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"sort"
	"time"
)

// revisionWriter uses length-prefixed strings and fixed-width numbers, so
// punctuation in a label or URL cannot shift the boundary between two fields.
// A bounded scratch buffer avoids a full JSON copy and per-timestamp encodings
// when every public page hashes the registry.
type revisionWriter struct {
	hash hash.Hash
	buf  [4096]byte
	n    int
}

func newRevisionWriter(kind string) *revisionWriter {
	w := &revisionWriter{hash: sha256.New()}
	w.text("newpress/navigation-revision/v2/" + kind)
	return w
}

func (w *revisionWriter) flush() {
	_, _ = w.hash.Write(w.buf[:w.n])
	w.n = 0
}

func (w *revisionWriter) number(value int64) {
	if len(w.buf)-w.n < 8 {
		w.flush()
	}
	binary.LittleEndian.PutUint64(w.buf[w.n:], uint64(value))
	w.n += 8
}

func (w *revisionWriter) text(value string) {
	w.number(int64(len(value)))
	for len(value) > 0 {
		if w.n == len(w.buf) {
			w.flush()
		}
		n := copy(w.buf[w.n:], value)
		w.n += n
		value = value[n:]
	}
}

func (w *revisionWriter) timestamp(value time.Time) {
	w.number(value.Unix())
	w.number(int64(value.Nanosecond()))
	_, offset := value.Zone()
	w.number(int64(offset))
}

func (w *revisionWriter) menu(menu Menu) {
	w.number(menu.ID)
	w.number(menu.Version)
	w.text(menu.Name)
	w.text(menu.Slug)
	w.text(menu.Description)
	w.number(int64(len(menu.Locations)))
	for _, location := range menu.Locations {
		w.text(location)
	}
	w.number(int64(len(menu.Items)))
	for _, item := range menu.Items {
		w.number(item.ID)
		w.number(item.MenuID)
		w.number(item.ParentID)
		w.number(int64(item.Position))
		w.text(item.Type)
		w.number(item.ObjectID)
		w.text(item.Label)
		w.text(item.URL)
		w.text(item.Description)
		w.text(item.Target)
		w.text(item.Rel)
		w.text(item.Icon)
		w.text(item.Accent)
		w.text(item.Presentation)
		w.badge(item.Badge)
		w.timestamp(item.CreatedAt)
		w.timestamp(item.UpdatedAt)
	}
	w.timestamp(menu.CreatedAt)
	w.timestamp(menu.UpdatedAt)
}

func (w *revisionWriter) badge(badge Badge) {
	w.text(badge.Text)
	w.text(badge.Style)
	w.text(badge.Placement)
	w.text(badge.Background)
	w.text(badge.Color)
	w.text(badge.BorderColor)
	w.text(badge.GradientTo)
	w.number(int64(badge.FontSize))
	w.number(int64(badge.Radius))
	w.number(int64(badge.OffsetX))
	w.number(int64(badge.OffsetY))
	if badge.HideOnMobile {
		w.number(1)
	} else {
		w.number(0)
	}
}

func (w *revisionWriter) revision() string {
	w.flush()
	var digest [sha256.Size]byte
	return hex.EncodeToString(w.hash.Sum(digest[:0])[:8])
}

// SnapshotRevision is the opaque registry revision used by navigation CSS,
// management ETags, portable exports and whole-registry optimistic writes.
func SnapshotRevision(snapshot Snapshot) string {
	w := newRevisionWriter("snapshot")
	w.number(int64(len(snapshot.Menus)))
	for _, menu := range snapshot.Menus {
		w.menu(menu)
	}
	locations := make([]string, 0, len(snapshot.Locations))
	for location := range snapshot.Locations {
		locations = append(locations, location)
	}
	sort.Strings(locations)
	w.number(int64(len(locations)))
	for _, location := range locations {
		w.text(location)
		w.number(snapshot.Locations[location])
	}
	w.number(int64(snapshot.MenuCount))
	w.number(int64(snapshot.ItemCount))
	w.timestamp(snapshot.UpdatedAt)
	return w.revision()
}

// MenuRevision includes all stored fields. A restored backup can reuse an ID
// and version for different content, so those counters alone are not validators.
func MenuRevision(menu Menu) string {
	w := newRevisionWriter("menu")
	w.menu(menu)
	return w.revision()
}
