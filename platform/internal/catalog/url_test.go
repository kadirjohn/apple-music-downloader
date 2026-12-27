package catalog

import (
	"errors"
	"testing"
)

func TestParseAppleURLAccepted(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want AppleLink
	}{
		{
			name: "album with i param resolves to the song",
			in:   "https://music.apple.com/us/album/example-title/123456789?i=987654321",
			want: AppleLink{Kind: LinkTrack, Storefront: "us", AlbumID: "123456789", TrackID: "987654321",
				Slug: "example-title", CleanURL: "https://music.apple.com/us/album/123456789?i=987654321"},
		},
		{
			name: "song path",
			in:   "https://music.apple.com/tr/song/example-title/987654321",
			want: AppleLink{Kind: LinkTrack, Storefront: "tr", TrackID: "987654321",
				Slug: "example-title", CleanURL: "https://music.apple.com/tr/song/987654321"},
		},
		{
			name: "tracking query is dropped",
			in:   "https://music.apple.com/gb/album/example/123456789?i=987654321&utm_source=example",
			want: AppleLink{Kind: LinkTrack, Storefront: "gb", AlbumID: "123456789", TrackID: "987654321",
				Slug: "example", CleanURL: "https://music.apple.com/gb/album/123456789?i=987654321"},
		},
		{
			name: "album without i stays a collection",
			in:   "https://music.apple.com/de/album/some-album/555",
			want: AppleLink{Kind: LinkAlbum, Storefront: "de", AlbumID: "555",
				Slug: "some-album", CleanURL: "https://music.apple.com/de/album/555"},
		},
		{
			name: "whitespace trimmed and case-folded host",
			in:   "  https://MUSIC.Apple.com/JP/song/x/42  ",
			want: AppleLink{Kind: LinkTrack, Storefront: "jp", TrackID: "42",
				Slug: "x", CleanURL: "https://music.apple.com/jp/song/42"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseAppleURL(tc.in)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

func TestParseAppleURLRejected(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"http scheme":        "http://music.apple.com/us/song/x/1",
		"userinfo":           "https://user:pw@music.apple.com/us/song/x/1",
		"explicit port":      "https://music.apple.com:8443/us/song/x/1",
		"loopback ip":        "https://127.0.0.1/us/song/x/1",
		"private ip":         "https://10.0.0.1/us/song/x/1",
		"control char":       "https://music.apple.com/us/song/x/1\x00",
		"missing storefront": "https://music.apple.com/song/x/1",
		"missing id":         "https://music.apple.com/us/song/notanid",
		"unknown kind":       "https://music.apple.com/us/movie/x/1",
		"bad i param":        "https://music.apple.com/us/album/x/1?i=abc",
		"empty":              "",
		"host suffix attack": "https://music.apple.com.evil.example/us/song/x/1",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseAppleURL(in)
			if err == nil {
				t.Fatalf("expected error for %q", in)
			}
			var invalid *ErrInvalidAppleURL
			if !errors.Is(err, ErrNotAppleURL) && !errors.As(err, &invalid) {
				t.Fatalf("unexpected error type: %v", err)
			}
		})
	}
}

func TestParseAppleURLNonApple(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"https://example.com/us/song/x/1",
		"spotify:track:abc",
		"just text",
	} {
		if _, err := ParseAppleURL(in); !errors.Is(err, ErrNotAppleURL) {
			t.Fatalf("%q: expected ErrNotAppleURL, got %v", in, err)
		}
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		kind QueryKind
	}{
		{"#Night_Road!", QueryHashtag},
		{"trk_jbswy3dpjbswy3dpjbswy3dpjb", QueryID},
		{"USABC2600001", QueryISRC},
		{"https://music.apple.com/us/song/x/1", QueryURL},
		{"night road", QueryText},
		{"https://example.com/x", QueryText},
	}
	for _, tc := range cases {
		got, _ := Classify(tc.in)
		if got != tc.kind {
			t.Fatalf("%q: got %s want %s", tc.in, got, tc.kind)
		}
	}
	kind, payload := Classify("#Night Road!")
	if kind != QueryHashtag || payload.(string) != "night_road" {
		t.Fatalf("hashtag normalisation: %v %v", kind, payload)
	}
}

func TestValidateISRC(t *testing.T) {
	t.Parallel()
	if v, ok := ValidateISRC(" usabc2600001 "); !ok || v != "USABC2600001" {
		t.Fatalf("got %q %v", v, ok)
	}
	for _, bad := range []string{"", "USABC260000", "USABC26000011", "1SABC2600001", "USABC26000X1"} {
		if _, ok := ValidateISRC(bad); ok {
			t.Fatalf("expected %q to fail", bad)
		}
	}
}
