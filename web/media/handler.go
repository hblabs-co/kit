package media

import (
	"io/fs"
	"net/http"
	"strings"

	"github.com/hblabs-co/kit/core/constants"
)

// ImmutableCacheControl is sent with every file Handler serves: the
// names carry a content hash, so a URL never changes meaning.
const ImmutableCacheControl = "public, max-age=31536000, immutable"

// Handler serves the derivative files in fsys (the media root) with
// ImmutableCacheControl. The request path, without its leading "/",
// is the file name inside fsys, so mount it behind StripPrefix:
//
//	mux.Handle("/media/", http.StripPrefix("/media/", media.Handler(mediaFS)))
//
// Directories (no listings), ManifestFile at the root, paths with
// ".." and anything missing answer 404. Conditional and range
// requests are handled by http.FileServerFS.
func Handler(fsys fs.FS) http.Handler {
	files := http.FileServerFS(fsys)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" || strings.HasSuffix(p, "/") || p == ManifestFile || strings.Contains(p, "..") {
			http.NotFound(w, r)
			return
		}
		if st, err := fs.Stat(fsys, p); err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set(constants.HeaderCacheControl, ImmutableCacheControl)
		files.ServeHTTP(w, r)
	})
}
