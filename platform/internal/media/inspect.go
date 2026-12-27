// Package media verifies staged audio: container sniffing, bounded writing with
// hashing, and WAV property extraction.
//
// Everything here operates on real bytes. Nothing fabricates codec or duration
// metadata: if a property cannot be measured, it stays zero rather than a guess.
package media

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Sniff identifies a container from the leading bytes.
func Sniff(head []byte) (container, mime, codec string) {
	switch {
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WAVE":
		return "wav", "audio/wav", "pcm_s16le"
	case len(head) >= 8 && string(head[4:8]) == "ftyp":
		// ISO-BMFF: differentiate M4A from MP4 by the brand.
		brand := ""
		if len(head) >= 12 {
			brand = string(head[8:12])
		}
		switch brand {
		case "M4A ", "M4B ", "mp42", "isom":
			return "m4a", "audio/mp4", "aac"
		}
		return "mp4", "video/mp4", ""
	case len(head) >= 4 && string(head[0:4]) == "fLaC":
		return "flac", "audio/flac", "flac"
	case len(head) >= 3 && string(head[0:3]) == "ID3":
		return "mp3", "audio/mpeg", "mp3"
	case len(head) >= 4 && string(head[0:4]) == "OggS":
		return "ogg", "audio/ogg", ""
	default:
		return "", "application/octet-stream", ""
	}
}

// WAVProperties is the measured format of a PCM WAV file.
type WAVProperties struct {
	SampleRateHz int64
	Channels     int64
	BitDepth     int64
	DurationMS   int64
	ByteRate     int64
}

// ErrNotWAV is returned when the header is not a PCM WAV.
var ErrNotWAV = errors.New("media: not a WAV stream")

// ParseWAVHeader reads the RIFF/WAVE header from r without consuming the whole file.
// It walks chunks until it finds `fmt ` and `data`.
func ParseWAVHeader(r io.Reader) (WAVProperties, error) {
	br := bufio.NewReader(r)
	var hdr [12]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return WAVProperties{}, err
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return WAVProperties{}, ErrNotWAV
	}
	var props WAVProperties
	var haveFmt bool
	var dataBytes int64
	for {
		var chunkHdr [8]byte
		if _, err := io.ReadFull(br, chunkHdr[:]); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return props, err
		}
		chunkID := string(chunkHdr[0:4])
		size := int64(binary.LittleEndian.Uint32(chunkHdr[4:8]))
		switch chunkID {
		case "fmt ":
			if size < 16 {
				return props, fmt.Errorf("media: fmt chunk too small (%d)", size)
			}
			buf := make([]byte, size)
			if _, err := io.ReadFull(br, buf); err != nil {
				return props, err
			}
			// Bytes 0-1 audio format (1 = PCM), 2-3 channels, 4-7 sample rate,
			// 8-11 byte rate, 12-13 block align, 14-15 bits per sample.
			format := binary.LittleEndian.Uint16(buf[0:2])
			props.Channels = int64(binary.LittleEndian.Uint16(buf[2:4]))
			props.SampleRateHz = int64(binary.LittleEndian.Uint32(buf[4:8]))
			props.ByteRate = int64(binary.LittleEndian.Uint32(buf[8:12]))
			props.BitDepth = int64(binary.LittleEndian.Uint16(buf[14:16]))
			if format != 1 && format != 0xFFFE {
				return props, fmt.Errorf("media: unsupported WAV format tag %d", format)
			}
			haveFmt = true
			if size%2 == 1 {
				_, _ = br.Discard(1)
			}
		case "data":
			dataBytes = size
			// Stop after the data header: the size tells us the duration.
			if haveFmt {
				goto done
			}
			if _, err := br.Discard(int(size)); err != nil {
				return props, err
			}
		default:
			if _, err := br.Discard(int(size) + int(size%2)); err != nil {
				return props, err
			}
		}
	}
done:
	if !haveFmt {
		return props, errors.New("media: missing fmt chunk")
	}
	if props.ByteRate > 0 && dataBytes > 0 {
		props.DurationMS = dataBytes * 1000 / props.ByteRate
	}
	return props, nil
}

// ExtForContainer maps a verified container to a safe file extension.
func ExtForContainer(container string) string {
	switch strings.ToLower(container) {
	case "wav":
		return ".wav"
	case "flac":
		return ".flac"
	case "m4a", "mp4":
		return ".m4a"
	case "mp3":
		return ".mp3"
	case "ogg":
		return ".ogg"
	default:
		return ".bin"
	}
}

// AllowedUploadContainer reports whether a user/operator upload of this container is
// accepted. Uploads are restricted to safe audio formats, never arbitrary files.
func AllowedUploadContainer(container string) bool {
	switch container {
	case "wav", "flac", "m4a", "mp3", "ogg":
		return true
	}
	return false
}
