package config

import "testing"

func TestParseCharts(t *testing.T) {
	got, err := ParseCharts("0:Global, 6:Techno (Peak Time / Driving)")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].GenreID != 6 || got[1].Name != "Techno (Peak Time / Driving)" {
		t.Fatalf("got %+v", got)
	}
	for _, bad := range []string{"", "x:Foo", "6", "6:", "-1:Neg"} {
		if _, err := ParseCharts(bad); err == nil {
			t.Errorf("ParseCharts(%q) should fail", bad)
		}
	}
}
