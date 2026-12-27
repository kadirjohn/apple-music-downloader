package media

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

// buildWAV makes a tiny PCM WAV in-memory.
func buildWAV(sampleRate int, channels, bits int, frames int) []byte {
	dataSize := frames * channels * bits / 8
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+dataSize))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	binary.Write(&b, binary.LittleEndian, uint32(16))
	binary.Write(&b, binary.LittleEndian, uint16(1))
	binary.Write(&b, binary.LittleEndian, uint16(channels))
	binary.Write(&b, binary.LittleEndian, uint32(sampleRate))
	binary.Write(&b, binary.LittleEndian, uint32(sampleRate*channels*bits/8))
	binary.Write(&b, binary.LittleEndian, uint16(channels*bits/8))
	binary.Write(&b, binary.LittleEndian, uint16(bits))
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(dataSize))
	b.Write(make([]byte, dataSize))
	return b.Bytes()
}

func TestParseWAVHeader(t *testing.T) {
	t.Parallel()
	data := buildWAV(44100, 2, 16, 44100) // exactly 1 second
	props, err := ParseWAVHeader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if props.SampleRateHz != 44100 || props.Channels != 2 || props.BitDepth != 16 {
		t.Fatalf("props: %+v", props)
	}
	if props.DurationMS != 1000 {
		t.Fatalf("duration: %d", props.DurationMS)
	}
}

func TestParseWAVRejectsNonPCM(t *testing.T) {
	t.Parallel()
	if _, err := ParseWAVHeader(strings.NewReader("not a wav file")); err != ErrNotWAV {
		t.Fatalf("expected ErrNotWAV, got %v", err)
	}
	// Truncated header.
	if _, err := ParseWAVHeader(bytes.NewReader(buildWAV(44100, 1, 16, 10)[:30])); err == nil {
		t.Fatal("truncated WAV must fail")
	}
}

func TestSniff(t *testing.T) {
	t.Parallel()
	cases := []struct {
		head      string
		container string
	}{
		{"RIFF\x00\x00\x00\x00WAVEfmt ", "wav"},
		{"\x00\x00\x00\x20ftypM4A ", "m4a"},
		{"fLaC\x00\x00\x00\x22", "flac"},
		{"ID3\x04\x00", "mp3"},
		{"OggS\x00\x02", "ogg"},
		{"randombyteshere", ""},
	}
	for _, tc := range cases {
		container, _, _ := Sniff([]byte(tc.head))
		if container != tc.container {
			t.Fatalf("Sniff(%q)=%q want %q", tc.head, container, tc.container)
		}
	}
}

func TestExtAndUploadAllowlist(t *testing.T) {
	t.Parallel()
	if ExtForContainer("wav") != ".wav" || ExtForContainer("flac") != ".flac" {
		t.Fatal("ext mapping")
	}
	if ExtForContainer("exe") != ".bin" {
		t.Fatal("unknown must map to a neutral extension")
	}
	if AllowedUploadContainer("exe") || AllowedUploadContainer("") {
		t.Fatal("non-audio uploads must be rejected")
	}
	if !AllowedUploadContainer("wav") {
		t.Fatal("wav must be allowed")
	}
}
