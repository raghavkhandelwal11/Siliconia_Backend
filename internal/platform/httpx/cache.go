package httpx

import (
	"fmt"
	"net/http"
	"time"
)

// Public marks a response that is the same for everyone (T9.3). Browsers and
// the CDN reuse it for fresh. For a further stale, the CDN still answers at
// once with the old copy while it fetches a new one, so a visitor does not
// wait for the backend. Never use it on anything that depends on who asks.
func Public(w http.ResponseWriter, fresh, stale time.Duration) {
	w.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d, s-maxage=%[1]d, stale-while-revalidate=%d",
		int(fresh.Seconds()), int(stale.Seconds())))
}
