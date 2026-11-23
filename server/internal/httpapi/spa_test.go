package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

// The binary embeds only a placeholder until web/ is built, so hashed-asset caching
// is checked here against a Nuxt-shaped file tree.
func TestSPA_CachesHashedAssetsForeverAndNeverTheIndex(t *testing.T) {
	h, err := spaHandler(fstest.MapFS{
		"index.html":        {Data: []byte("<html>index</html>")},
		"_nuxt/entry.A1.js": {Data: []byte("console.log(1)")},
		"favicon.ico":       {Data: []byte("ico")},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, cache, body string
		status            int
	}{
		{"/_nuxt/entry.A1.js", "public, max-age=31536000, immutable", "console.log(1)", 200},
		{"/favicon.ico", "no-cache", "ico", 200},
		{"/", "no-store", "<html>index</html>", 200},
		{"/index.html", "no-store", "<html>index</html>", 200},
		{"/knowledge-bases/1/documents", "no-store", "<html>index</html>", 200},
		{"/_nuxt/old.B2.js", "", "404 page not found\n", 404},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != tc.status || rec.Header().Get("Cache-Control") != tc.cache || rec.Body.String() != tc.body {
			t.Errorf("%s: want %d %q %q, got %d %q %q", tc.path, tc.status, tc.cache, tc.body, rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
		}
	}
}
