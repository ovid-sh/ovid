package tool

import (
	"context"
	"io"
	"path/filepath"

	"ovid/internal/module"
)

// FetchOpts configures `ovid fetch`.
type FetchOpts struct {
	Pin     bool
	Verify  bool
	Offline bool
}

// Fetch resolves every `fetch` entry in ovid.mod, caches content-addressed copies
// in .ovid/cache, optionally pins missing sha256: hashes in ovid.mod (--pin),
// or requires every entry to be pinned and verified (--verify).
func Fetch(dir string, o FetchOpts, w io.Writer) (exit int) {
	if o.Pin && o.Verify {
		_ = fail(w, "usage", "--pin and --verify cannot be combined", "")
		return ExitUsage
	}
	ctx := context.Background()
	if o.Pin {
		writer, code := lockModule(dir, false, w)
		if writer == nil {
			return code
		}
		defer writer.finish(w, &exit)
		ctx = writer.ctx
	}
	root, err := module.Find(dir)
	if err != nil {
		return fail(w, "load", err.Error(), "")
	}
	specs, modSrc, err := module.ParseFetches(root)
	if err != nil {
		return fail(w, "load", err.Error(), "")
	}
	fetched, cached, pinned, errs := 0, 0, 0, 0
	toPin := map[string]string{}
	for _, spec := range specs {
		if o.Verify && spec.SHA256 == "" {
			emit(w, map[string]any{
				"fact":    "error",
				"code":    "unpinned",
				"pkg":     spec.Pkg,
				"url":     spec.URL,
				"message": "fetch entry has no sha256 pin; run `ovid fetch --pin`",
			})
			errs++
			continue
		}
		data, sha, fromCache, ferr := module.ResolveFetchContext(ctx, root, spec, o.Offline)
		if ctx.Err() != nil {
			return fail(w, "canceled", ctx.Err().Error(), "")
		}
		if ferr != nil {
			emit(w, map[string]any{
				"fact":    "error",
				"code":    "fetch",
				"pkg":     spec.Pkg,
				"url":     spec.URL,
				"message": ferr.Error(),
			})
			errs++
			continue
		}
		if fromCache {
			cached++
		} else {
			fetched++
		}
		isPinned := spec.SHA256 != ""
		if o.Pin && !isPinned {
			toPin[spec.Pkg] = sha
			isPinned = true
		}
		if isPinned {
			pinned++
		}
		emit(w, map[string]any{
			"fact":   "fetch",
			"pkg":    spec.Pkg,
			"url":    spec.URL,
			"sha256": sha,
			"pinned": isPinned,
			"cached": fromCache,
			"bytes":  len(data),
		})
	}
	if errs > 0 {
		emit(w, map[string]any{
			"fact":    "summary",
			"ok":      false,
			"errors":  errs,
			"total":   len(specs),
			"fetched": fetched,
			"cached":  cached,
			"pinned":  pinned,
		})
		return ExitFail
	}
	pinnedWritten := 0
	if o.Pin && len(toPin) > 0 {
		newMod, n := module.PinModFetches(modSrc, toPin)
		pinnedWritten = n
		if _, werr := module.WriteFilesContext(ctx, map[string][]byte{filepath.Join(root, "ovid.mod"): newMod}, 0); werr != nil {
			if werr == context.Canceled {
				return fail(w, "canceled", werr.Error(), "")
			}
			return fail(w, "write", werr.Error(), "")
		}
	}
	emit(w, map[string]any{
		"fact":           "summary",
		"ok":             true,
		"total":          len(specs),
		"fetched":        fetched,
		"cached":         cached,
		"pinned":         pinned,
		"pinned_written": pinnedWritten,
	})
	return ExitOK
}
