package htmldocument

import "testing"

func TestReadRemoteRejectsAbsoluteAndTraversalPaths(t *testing.T) {
	called := 0
	g := &resourceGraph{
		valid: func() bool { return true },
		remoteRead: func(assetPath string, limit int) ([]byte, error) {
			called++
			return []byte("body { color: #111; }"), nil
		},
		files:  map[string]resourceFile{},
		active: map[string]bool{},
		report: ResourceReport{},
	}

	rejected := []struct {
		name string
		base string
		ref  string
	}{
		{name: "leading slash base", base: "/ws/doc.html", ref: "style.css"},
		{name: "leading backslash base", base: `\ws\doc.html`, ref: "style.css"},
		{name: "drive volume base", base: `C:\ws\doc.html`, ref: "style.css"},
		{name: "forward slash drive base", base: "C:/ws/doc.html", ref: "style.css"},
		{name: "drive relative base", base: "c:doc.html", ref: "style.css"},
		{name: "whitespace prefixed drive base", base: ` C:\ws\doc.html`, ref: "style.css"},
		{name: "dot prefixed drive base", base: "./C:/ws/doc.html", ref: "style.css"},
		{name: "unc base", base: `\\server\share\doc.html`, ref: "style.css"},
		{name: "dotdot base", base: "../doc.html", ref: "style.css"},
		{name: "ref traversal past base", base: "sub/doc.html", ref: "../../secret.css"},
	}
	for _, tc := range rejected {
		t.Run(tc.name, func(t *testing.T) {
			called = 0
			if _, _, _, err := g.readRemote(tc.base, tc.ref, "css"); err == nil {
				t.Fatalf("readRemote(%q, %q) succeeded, want rejection", tc.base, tc.ref)
			}
			if called != 0 {
				t.Fatalf("remoteRead called %d times on rejected path", called)
			}
		})
	}

	validCases := []struct {
		name string
		base string
		ref  string
		want string
	}{
		{name: "relative subpath", base: "sub/doc.html", ref: "style.css", want: "sub/style.css"},
		{name: "non-drive colon in filename", base: "notes/2026-12-09T10:00.html", ref: "style.css", want: "notes/style.css"},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			_, resolved, _, err := g.readRemote(tc.base, tc.ref, "css")
			if err != nil {
				t.Fatalf("valid readRemote(%q, %q) failed: %v", tc.base, tc.ref, err)
			}
			if resolved != tc.want {
				t.Fatalf("resolved = %q, want %q", resolved, tc.want)
			}
		})
	}
}

func TestHasWindowsDrivePrefix(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{path: `C:\ws\doc.html`, want: true},
		{path: "C:/ws/doc.html", want: true},
		{path: "c:doc.html", want: true},
		{path: "Z:", want: true},
		{path: "a:", want: true},
		{path: "", want: false},
		{path: "C", want: false},
		{path: ":", want: false},
		{path: "1:doc.html", want: false},
		{path: "notes/2026-12-09T10:00.html", want: false},
		{path: "./C:/ws/doc.html", want: false},
	}
	for _, tc := range cases {
		if got := hasWindowsDrivePrefix(tc.path); got != tc.want {
			t.Errorf("hasWindowsDrivePrefix(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}
