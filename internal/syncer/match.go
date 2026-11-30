package syncer

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/chandlerreid/music-playlisting/internal/applemusic"
	"github.com/chandlerreid/music-playlisting/internal/beatport"
)

var (
	nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)
	// Apple often omits "(Original Mix)" / "(Extended Mix)"; Beatport always has a mix name.
	defaultMixes = map[string]bool{"original mix": true, "extended mix": true, "extended": true, "original": true}
)

// normalize lowercases, strips accents and punctuation.
func normalize(s string) string {
	t := transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	s, _, _ = transform.String(t, s)
	s = strings.ToLower(s)
	s = nonAlnum.ReplaceAllString(s, " ")
	return strings.Join(strings.Fields(s), " ")
}

// searchTerm builds the Apple catalog search query for a Beatport track.
func searchTerm(t beatport.Track) string {
	title := t.Name
	if t.MixName != "" && !defaultMixes[strings.ToLower(t.MixName)] {
		title = t.Title()
	}
	artist := ""
	if len(t.Artists) > 0 {
		artist = t.Artists[0].Name
	}
	return strings.TrimSpace(title + " " + artist)
}

// bestSearchMatch picks the first result whose title contains the track name
// and whose artist string mentions at least one Beatport artist, and, for
// non-default mixes (remixes, dubs), also contains the mix name. This favors
// missing a match over adding the wrong song.
func bestSearchMatch(t beatport.Track, songs []applemusic.Song) (applemusic.Song, bool) {
	name := normalize(t.Name)
	mix := ""
	if t.MixName != "" && !defaultMixes[strings.ToLower(t.MixName)] {
		mix = normalize(strings.TrimSuffix(strings.TrimSuffix(t.MixName, " Mix"), " Remix"))
	}
	for _, s := range songs {
		title := normalize(s.Attributes.Name)
		if !strings.Contains(title, name) {
			continue
		}
		if mix != "" && !strings.Contains(title, mix) {
			continue
		}
		artists := normalize(s.Attributes.ArtistName)
		for _, a := range t.Artists {
			if n := normalize(a.Name); n != "" && strings.Contains(artists, n) {
				return s, true
			}
		}
	}
	return applemusic.Song{}, false
}
