package main

import (
	"archive/zip"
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
		return refusal("stopped after 10 redirects")
	}
	if req.URL.Scheme != "https" {
		return refusal(fmt.Sprintf("refusing redirect to non-HTTPS URL %q", req.URL))
	}
	return nil
}

// httpTransport overrides the transport of every client; nil means Go's
// default. A variable so tests can trust a test server's certificate.
var httpTransport http.RoundTripper

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: httpsOnlyRedirect, Transport: httpTransport}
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

// download fetches a package into name inside root. Each URL is retried on
// transient failures before the next one is tried, and the result is verified
// to be a VSIX before it is renamed from its temporary name — so neither an
// interrupted run nor an error page served with status 200 ever leaves a bad
// .vsix behind under the final name.
func download(ctx context.Context, c *http.Client, urls []string, root *os.Root, name string, fn progressFunc, onRetry retryFunc) (int64, error) {
	if len(urls) == 0 {
		return 0, errors.New("marketplace response contained no download URLs")
	}
	tmp := name + ".part"
	var lastErr error
	for _, u := range urls {
		n, err := withRetry(ctx, onRetry, func() (int64, error) {
			n, err := fetchTo(ctx, c, u, root, tmp, fn)
			if err == nil {
				err = verifyVSIX(root, tmp)
			}
			return n, err
		})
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
		return 0, refusal(fmt.Sprintf("refusing non-HTTPS download URL %q", rawURL))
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
		return 0, newStatusError("download", resp)
	}
	f, err := root.Create(name)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(&progressWriter{w: f, total: resp.ContentLength, fn: fn}, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && resp.ContentLength >= 0 && n != resp.ContentLength {
		err = fmt.Errorf("%w: got %d of %d bytes", io.ErrUnexpectedEOF, n, resp.ContentLength)
	}
	if err != nil {
		root.Remove(name)
		return 0, err
	}
	return n, nil
}

// verifyVSIX checks that a downloaded file is structurally a VSIX: a readable
// ZIP archive — its directory sits at the end, so a truncated file fails here
// too — that contains the package manifest. This catches proxies and CDNs
// answering 200 with an error page in place of the package.
func verifyVSIX(root *os.Root, name string) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return fmt.Errorf("%w (%v)", errCorrupt, err)
	}
	for _, zf := range zr.File {
		if zf.Name == "extension.vsixmanifest" {
			return nil
		}
	}
	return fmt.Errorf("%w (ZIP archive without extension.vsixmanifest)", errCorrupt)
}
