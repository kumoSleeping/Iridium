// Package webm writes small silent WebM videos of a screen, in pure Go: browsers play them as they are.
package webm

import (
	"encoding/binary"
	"image"
	"math"
	"time"
)

// Writer collects one video. Its pictures all have the size it was made for.
type Writer struct {
	enc    *encoder
	groups []group // each starts with a key frame
	size   int
}

type group struct {
	at     time.Duration
	blocks []byte
}

// A place to jump to at least this often: a player decodes from the key frame before it.
const keyEvery = 30 * time.Second

func NewWriter(w, h int) *Writer { return &Writer{enc: newEncoder(w, h)} }

// Add shows img from at on, later than the one before, at quality index q, 0 (best) to 127.
// added is what it takes in the file: nothing when it is the same picture.
func (w *Writer) Add(img *image.RGBA, at time.Duration, q int) (added int) {
	n := len(w.groups)
	key := n == 0 || at-w.groups[n-1].at > keyEvery
	frame, isKey, _ := w.enc.encode(img, q, key)
	if frame != nil {
		w.put(frame, at, isKey)
	}
	return len(frame)
}

func (w *Writer) put(frame []byte, at time.Duration, key bool) {
	if key {
		w.groups = append(w.groups, group{at: at})
	}
	g := &w.groups[len(w.groups)-1]
	flags := byte(0)
	if key {
		flags = 0x80
	}
	block := binary.BigEndian.AppendUint16([]byte{0x81}, uint16((at - g.at).Milliseconds()))
	g.blocks = append(g.blocks, element(0xA3, append(append(block, flags), frame...))...)
	w.size += len(frame) + 16
}

// Size is that of the pictures.
func (w *Writer) Size() (width, height int) { return w.enc.w, w.enc.h }

// Len is about how large the file is by now.
func (w *Writer) Len() int { return w.size }

// Bytes is the video, which ends at end. Nothing may be added afterwards. nil: it has no picture.
func (w *Writer) Bytes(end time.Duration) []byte {
	if len(w.groups) == 0 {
		return nil
	}
	info := element(0x1549A966, join(
		number(0x2AD7B1, 1_000_000), // times are in ms
		element(0x4489, binary.BigEndian.AppendUint64(nil, math.Float64bits(float64(end.Milliseconds())))),
		element(0x4D80, []byte("Iridium")), element(0x5741, []byte("Iridium"))))
	tracks := element(0x1654AE6B, element(0xAE, join(
		number(0xD7, 1), number(0x73C5, 1), number(0x83, 1), number(0x9C, 0), element(0x86, []byte("V_VP8")),
		element(0xE0, join(number(0xB0, uint64(w.enc.w)), number(0xBA, uint64(w.enc.h)))))))
	// The list of places to jump to comes last; a pointer to it first, of a fixed length.
	seek := func(to int) []byte {
		pos := binary.BigEndian.AppendUint64(nil, uint64(to))
		return element(0x114D9B74, element(0x4DBB, join(element(0x53AB, []byte{0x1C, 0x53, 0xBB, 0x6B}), element(0x53AC, pos))))
	}
	at := len(seek(0)) + len(info) + len(tracks)
	var clusters, cues []byte
	for _, g := range w.groups {
		ms := number(0xE7, uint64(g.at.Milliseconds()))
		cues = append(cues, element(0xBB, join(number(0xB3, uint64(g.at.Milliseconds())),
			element(0xB7, join(number(0xF7, 1), number(0xF1, uint64(at+len(clusters)))))))...)
		clusters = append(clusters, element(0x1F43B675, join(ms, g.blocks))...)
	}
	head := element(0x1A45DFA3, join(number(0x4286, 1), number(0x42F7, 1), number(0x42F2, 4), number(0x42F3, 8),
		element(0x4282, []byte("webm")), number(0x4287, 2), number(0x4285, 2)))
	return append(head, element(0x18538067, join(seek(at+len(clusters)), info, tracks, clusters, element(0x1C53BB6B, cues)))...)
}

func join(parts ...[]byte) (out []byte) {
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// element is one of the container's, its length in eight bytes.
func element(id uint32, body []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, id)
	for out[0] == 0 {
		out = out[1:]
	}
	out = binary.BigEndian.AppendUint64(out, 1<<56|uint64(len(body)))
	return append(out, body...)
}

func number(id uint32, v uint64) []byte { return element(id, binary.BigEndian.AppendUint64(nil, v)) }
