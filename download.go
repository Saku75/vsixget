package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// httpsOnlyRedirect enforces the HTTPS-only rule on every redirect hop, not
// just the initial URL — Go's default policy would happily follow an
// https-to-http downgrade redirect. Setting CheckRedirect also disables the
// default 10-hop limit, so it is restored here.
func httpsOnlyRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("refusing redirect to non-HTTPS URL %q", req.URL)
	}
	return nil
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: httpsOnlyRedirect}
}

// progressFunc reports bytes received so far and the expected total
// (-1 when the server does not say).
type progressFunc func(done, total int64)

type progressWriter struct {
	w     io.Writer
	done  int64
	total int64
	fn    progressFunc
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	if p.fn != nil {
		p.fn(p.done, p.total)
	}
	return n, err
}

// download fetches the first URL that works into name inside root, writing
// through a temporary file so an interrupted run never leaves a partial .vsix
// behind under the final name.
func download(ctx context.Context, c *http.Client, urls []string, root *os.Root, name string, fn progressFunc) (int64, error) {
	if len(urls) == 0 {
		return 0, errors.New("marketplace response contained no download URLs")
	}
	tmp := name + ".part"
	var lastErr error
	for _, u := range urls {
		n, err := fetchTo(ctx, c, u, root, tmp, fn)
		if err == nil {
			if rerr := root.Rename(tmp, name); rerr != nil {
				root.Remove(tmp)
				return 0, rerr
			}
			return n, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break // cancelled: skip fallback URLs
		}
	}
	root.Remove(tmp)
	return 0, lastErr
}

func fetchTo(ctx context.Context, c *http.Client, rawURL string, root *os.Root, name string, fn progressFunc) (int64, error) {
	// Asset URLs come from the (untrusted) marketplace response; never follow
	// them onto plain http or a non-HTTP scheme.
	if u, err := url.Parse(rawURL); err != nil {
		return 0, err
	} else if u.Scheme != "https" {
		return 0, fmt.Errorf("refusing non-HTTPS download URL %q", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "vsixget/"+version)
	resp, err := c.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("download failed: %s", resp.Status)
	}
	f, err := root.Create(name)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(&progressWriter{w: f, total: resp.ContentLength, fn: fn}, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		root.Remove(name)
		return 0, err
	}
	return n, nil
}
