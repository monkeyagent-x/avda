package javdb

import "testing"

func TestPreferOriginalCoverURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://tp.mllsh.com/rhe951l4q/small_covers/bk/bKvRnB.jpg", "https://tp.mllsh.com/rhe951l4q/covers/bk/bKvRnB.jpg"},
		{"https://c0.jdbstatic.com/thumbs/bk/bKvRnB.jpg", "https://c0.jdbstatic.com/covers/bk/bKvRnB.jpg"},
		{"https://tp.mllsh.com/rhe951l4q/covers/bk/bKvRnB.jpg", "https://tp.mllsh.com/rhe951l4q/covers/bk/bKvRnB.jpg"},
		{"https://www.javbus.com/pics/cover/cra5_b.jpg", "https://www.javbus.com/pics/cover/cra5_b.jpg"},
		{"http://tp.mllsh.com/rhe951l4q/small_covers/bk/bKvRnB.jpg", "http://tp.mllsh.com/rhe951l4q/small_covers/bk/bKvRnB.jpg"},
	}
	for _, item := range cases {
		if got := PreferOriginalCoverURL(item.raw); got != item.want {
			t.Fatalf("PreferOriginalCoverURL(%q) = %q, want %q", item.raw, got, item.want)
		}
	}
}
