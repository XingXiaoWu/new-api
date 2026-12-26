package jsplugin

import (
	"encoding/binary"
	"io"
	"math"
	"math/bits"
)

const (
	ebmlHeader  = 0x1A45DFA3
	webmSegment = 0x18538067
	webmInfo    = 0x1549A966
	webmTracks  = 0x1654AE6B
	webmEntry   = 0xAE
	webmCluster = 0x1F43B675
)

type webmMetadata struct {
	file                           io.ReaderAt
	remaining                      int
	docType, segment, info, tracks bool
	mediaType                      string
	scale                          uint64
	ticks                          float64
}

// MIME sniffing identifies the container, not the tracks. Duration is in
// Segment ticks, with a default TimestampScale of 1 ms (RFC 9559).
func inspectWebM(file io.ReaderAt, size int64) (string, float64) {
	m := webmMetadata{file: file, remaining: 4096}
	if !m.parse(0, 0, size) || m.mediaType == "" {
		return "", 0
	}
	if m.scale == 0 {
		m.scale = 1_000_000
	}
	return m.mediaType, m.ticks * float64(m.scale) / 1e9
}

// Only descend Header and Segment -> Info / Tracks -> TrackEntry. Skip
// unrelated payloads (including cluster data) by offset. Each element costs
// one bounded read: up to 4 ID bytes, 8 size bytes and 8 scalar bytes.
func (m *webmMetadata) parse(parent uint64, offset, end int64) bool {
	var buf [20]byte
	var trackType uint64
	for offset < end {
		if m.remaining == 0 {
			return false
		}
		m.remaining--
		b := buf[:min(int64(len(buf)), end-offset)]
		if _, err := m.file.ReadAt(b, offset); err != nil {
			return false
		}
		id, header, size, ok := webmElementHeader(b)
		if !ok {
			return false
		}
		start := offset + int64(header)
		if size == -1 {
			if !(parent == 0 && id == webmSegment || parent == webmSegment && id == webmCluster) {
				return false
			}
			size = end - start
		}
		if size > end-start {
			return false
		}
		offset = start + size
		value := b[header : header+min(8, int(size))]
		switch parent {
		case 0:
			switch id {
			case ebmlHeader:
				if m.docType || !m.parse(id, start, offset) {
					return false
				}
			case webmSegment:
				if !m.docType || m.segment || !m.parse(id, start, offset) {
					return false
				}
				m.segment = true
			case 0xEC, 0xBF: // Void, CRC-32
			default:
				return false
			}
		case ebmlHeader:
			if id == 0x4282 { // DocType
				if m.docType || string(value) != "webm" {
					return false
				}
				m.docType = true
			}
		case webmSegment:
			switch id {
			case webmInfo:
				if m.info || !m.parse(id, start, offset) {
					return false
				}
				m.info = true
			case webmTracks:
				if m.tracks || !m.parse(id, start, offset) {
					return false
				}
				m.tracks = true
			}
		case webmTracks:
			if id == webmEntry && !m.parse(id, start, offset) {
				return false
			}
		case webmEntry:
			if id == 0x83 { // TrackType
				if trackType != 0 || size > 8 {
					return false
				}
				trackType = webmUint(value)
				if trackType == 0 {
					return false
				}
			}
		case webmInfo:
			switch id {
			case 0x2AD7B1: // TimestampScale, nanoseconds per tick
				if m.scale != 0 || size > 8 {
					return false
				}
				m.scale = webmUint(value)
				if m.scale == 0 {
					return false
				}
			case 0x4489: // Duration
				if m.ticks != 0 {
					return false
				}
				switch size {
				case 4:
					m.ticks = float64(math.Float32frombits(binary.BigEndian.Uint32(value)))
				case 8:
					m.ticks = math.Float64frombits(binary.BigEndian.Uint64(value))
				default:
					return false
				}
				if !(m.ticks > 0) || math.IsInf(m.ticks, 0) {
					return false
				}
			}
		}
	}
	if parent == ebmlHeader {
		return m.docType
	}
	if parent == webmEntry {
		switch trackType {
		case 1:
			m.mediaType = "video/webm"
		case 2:
			if m.mediaType == "" {
				m.mediaType = "audio/webm"
			}
		default:
			return false
		}
	}
	return true
}

// EBML uses variable-width integers. The marker is part of an element ID,
// but not a size. A size with all data bits set means unknown length (-1).
func webmElementHeader(b []byte) (id uint64, header int, size int64, ok bool) {
	if len(b) < 2 {
		return 0, 0, 0, false
	}
	idLen := bits.LeadingZeros8(b[0]) + 1
	if idLen > 4 || idLen >= len(b) {
		return 0, 0, 0, false
	}
	sizeLen := bits.LeadingZeros8(b[idLen]) + 1
	header = idLen + sizeLen
	if sizeLen > 8 || header > len(b) {
		return 0, 0, 0, false
	}
	mask := int64(1)<<(7*sizeLen) - 1
	size = int64(webmUint(b[idLen:header])) & mask
	if size == mask {
		size = -1
	}
	return webmUint(b[:idLen]), header, size, true
}

func webmUint(b []byte) uint64 {
	var n uint64
	for _, v := range b {
		n = n<<8 | uint64(v)
	}
	return n
}
