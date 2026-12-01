//go:build js && wasm && !wasm_thin

// Core WebAssembly entry point for ruspell (intended to run inside a Web Worker).
//
// Starts immediately in layout-only mode (ruspell.New()) with zero embedded model data.
// The host Web Worker fetches only the required model/*.gz files on demand and loads them
// via ruspellInit(filesMap) or incrementally via ruspellLoadTable(name, uint8Array).
//
// Build:
//
//	GOOS=js GOARCH=wasm go build -ldflags="-s -w" -o bin/ruspell-core.wasm ./cmd/ruspell-wasm
package main

import (
	"encoding/json"
	"strings"
	"syscall/js"

	"github.com/DimaKorshikov/ruspeller"
)

var eng *ruspell.Engine

type callRequest struct {
	Text                   string `json:"text"`
	Profile                string `json:"profile,omitempty"`
	DisableLayout          bool   `json:"disable_layout,omitempty"`
	DisableTypos           bool   `json:"disable_typos,omitempty"`
	DisableBigrams         bool   `json:"disable_bigrams,omitempty"`
	DisableRealWordContext bool   `json:"disable_real_word_context,omitempty"`
	DisableSegmentation    bool   `json:"disable_segmentation,omitempty"`
	DisableSplit           bool   `json:"disable_split,omitempty"`
	DisableMerge           bool   `json:"disable_merge,omitempty"`
	ByWords                bool   `json:"by_words,omitempty"`
}

func jsonResp(ok bool, data any, errMsg string) string {
	type resp struct {
		OK    bool   `json:"ok"`
		Data  any    `json:"data,omitempty"`
		Error string `json:"error,omitempty"`
	}
	b, _ := json.Marshal(resp{OK: ok, Data: data, Error: errMsg})
	return string(b)
}

func jsBytes(v js.Value) []byte {
	n := v.Get("byteLength").Int()
	buf := make([]byte, n)
	js.CopyBytesToGo(buf, v)
	return buf
}

func parseTextOrOptions(payload string) (string, ruspell.Options) {
	trimmed := strings.TrimSpace(payload)
	if strings.HasPrefix(trimmed, "{") {
		var req callRequest
		if err := json.Unmarshal([]byte(trimmed), &req); err == nil {
			opts := ruspell.Options{
				Profile:                ruspell.ProfileSafe,
				DisableLayout:          req.DisableLayout,
				DisableTypos:           req.DisableTypos,
				DisableBigrams:         req.DisableBigrams,
				DisableRealWordContext: req.DisableRealWordContext,
				DisableSegmentation:    req.DisableSegmentation,
				DisableSplit:           req.DisableSplit,
				DisableMerge:           req.DisableMerge,
				ByWords:                req.ByWords,
			}
			if strings.EqualFold(req.Profile, "balanced") {
				opts.Profile = ruspell.ProfileBalanced
			}
			return req.Text, opts
		}
	}
	return payload, ruspell.Options{Profile: ruspell.ProfileSafe}
}

func main() {
	eng = ruspell.New()

	js.Global().Set("ruspellVersion", js.FuncOf(func(this js.Value, args []js.Value) any {
		return ruspell.Version
	}))

	js.Global().Set("ruspellProfile", js.FuncOf(func(this js.Value, args []js.Value) any {
		return "core"
	}))

	// ruspellInit({ "manifest.json": Uint8Array, "unigrams.tsv.gz": Uint8Array, ... })
	js.Global().Set("ruspellInit", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 || args[0].Type() != js.TypeObject {
			return jsonResp(false, nil, "expected object mapping filename -> Uint8Array")
		}
		keys := js.Global().Get("Object").Call("keys", args[0])
		if keys.Length() == 0 {
			eng = ruspell.New()
			return jsonResp(true, eng.Stats(), "")
		}
		files := make(map[string][]byte, keys.Length())
		for i := 0; i < keys.Length(); i++ {
			k := keys.Index(i).String()
			files[k] = jsBytes(args[0].Get(k))
		}
		loaded, err := ruspell.LoadMemory(files)
		if err != nil {
			return jsonResp(false, nil, err.Error())
		}
		eng = loaded
		return jsonResp(true, eng.Stats(), "")
	}))

	// ruspellLoadTable("bigrams.tsv.gz", Uint8Array)
	js.Global().Set("ruspellLoadTable", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 2 {
			return jsonResp(false, nil, "expected (name, Uint8Array)")
		}
		if err := eng.LoadTable(args[0].String(), jsBytes(args[1])); err != nil {
			return jsonResp(false, nil, err.Error())
		}
		return jsonResp(true, eng.Stats(), "")
	}))

	js.Global().Set("ruspellCall", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 {
			return jsonResp(false, nil, "expected (method, payload)")
		}
		method := args[0].String()
		payload := ""
		if len(args) >= 2 {
			payload = args[1].String()
		}
		switch method {
		case "stats":
			return jsonResp(true, map[string]any{
				"version":     ruspell.Version,
				"profile":     "core",
				"fingerprint": eng.Fingerprint(),
				"stats":       eng.Stats(),
				"manifest":    eng.Manifest(),
			}, "")
		case "fix_layout":
			return jsonResp(true, eng.FixLayout(payload), "")
		case "fix":
			txt, opts := parseTextOrOptions(payload)
			return jsonResp(true, eng.FixWithOptions(txt, opts), "")
		case "check":
			txt, opts := parseTextOrOptions(payload)
			return jsonResp(true, eng.CheckWithOptions(txt, opts), "")
		case "with_whitelist":
			var words []string
			for _, ln := range strings.Split(payload, "\n") {
				w := strings.TrimSpace(ln)
				if w != "" && !strings.HasPrefix(w, "#") {
					words = append(words, w)
				}
			}
			eng = eng.WithWhitelist(words...)
			return jsonResp(true, eng.Stats(), "")
		case "with_overrides":
			var pairs map[string]string
			if err := json.Unmarshal([]byte(payload), &pairs); err != nil {
				return jsonResp(false, nil, "invalid overrides JSON: "+err.Error())
			}
			eng = eng.WithOverrides(pairs)
			return jsonResp(true, eng.Stats(), "")
		default:
			return jsonResp(false, nil, "unknown method: "+method)
		}
	}))

	select {}
}
