package httpserver

import (
	"net/http"
	"strconv"
)

// Settings documents are bounded and encoded before selecting a successful
// response. Recheck after preparation and again before the final body write.
func (s *Server) writeSettingsExport(w http.ResponseWriter, r *http.Request, filename string, payload []byte, access func() error) {
	if !s.recheckDiagnosticPage(w, r, access) {
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	if !s.recheckDiagnosticPage(w, r, access) {
		return
	}
	output := privateResponse(w, r, access)
	output.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := output.Write(payload); err != nil {
		panic(http.ErrAbortHandler)
	}
}
