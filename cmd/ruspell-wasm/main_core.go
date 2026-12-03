//go:build js && wasm && !wasm_thin

// Core WebAssembly entry point for ruspell (intended to run inside a Web Worker).
//
// Starts immediately in layout-only mode (ruspell.New()) with zero embedded model data.
// The host Web Worker fetches only the required model/*.gz files on demand and loads them
// via ruspellInit(filesMap) or incrementally via ruspellLoadTable(name, uint8Array).
//
// Build:
//
//	GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o bin/ruspell-core.wasm ./cmd/ruspell-wasm
package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"syscall/js"

	"github.com/DimaKorshikov/ruspeller"
)

const (
	maxWasmInitFiles      = 16
	maxWasmFileBytes      = 32 << 20 // 32 MiB per single model file
	maxWasmTotalInitBytes = 64 << 20 // 64 MiB total across one ruspellInit() call
	maxWasmTextBytes      = 4 << 20  // 4 MiB per text call
)

var eng *ruspell.Engine

func jsonResp(ok bool, data any, errMsg string) string {
	type resp struct {
		OK    bool   `json:"ok"`
		Data  any    `json:"data,omitempty"`
		Error string `json:"error,omitempty"`
	}
	b, _ := json.Marshal(resp{OK: ok, Data: data, Error: errMsg})
	return string(b)
}

func isPlainJSObject(v js.Value) bool {
	if v.IsNull() || v.IsUndefined() || v.Type() != js.TypeObject {
		return false
	}
	objCtor := js.Global().Get("Object")
	proto := objCtor.Call("getPrototypeOf", v)
	if proto.IsNull() {
		return true
	}
	return proto.Equal(objCtor.Get("prototype"))
}

func validateUint8Array(v js.Value, maxBytes int) (int, error) {
	if v.IsNull() || v.IsUndefined() || v.Type() != js.TypeObject {
		return 0, fmt.Errorf("expected Uint8Array or Uint8ClampedArray")
	}
	u8 := js.Global().Get("Uint8Array")
	u8c := js.Global().Get("Uint8ClampedArray")
	isU8 := !u8.IsUndefined() && v.InstanceOf(u8)
	isU8c := !u8c.IsUndefined() && v.InstanceOf(u8c)
	if !isU8 && !isU8c {
		return 0, fmt.Errorf("expected Uint8Array or Uint8ClampedArray (ArrayBuffer is not accepted directly)")
	}
	bl := v.Get("byteLength")
	if bl.Type() != js.TypeNumber {
		return 0, fmt.Errorf("invalid Uint8Array byteLength")
	}
	n := bl.Int()
	if n < 0 || n > maxBytes {
		return 0, fmt.Errorf("payload size %d exceeds limit %d bytes", n, maxBytes)
	}
	return n, nil
}

func copyCheckedBytes(v js.Value, n int) []byte {
	buf := make([]byte, n)
	if n > 0 {
		js.CopyBytesToGo(buf, v)
	}
	return buf
}

func readOptBool(obj js.Value, key string) (bool, error) {
	v := obj.Get(key)
	if v.IsUndefined() || v.IsNull() {
		return false, nil
	}
	if v.Type() != js.TypeBoolean {
		return false, fmt.Errorf("option %q must be boolean", key)
	}
	return v.Bool(), nil
}

func parseOptionsObject(obj js.Value) (ruspell.Options, error) {
	opts := ruspell.Options{Profile: ruspell.ProfileSafe}
	if !isPlainJSObject(obj) {
		return opts, fmt.Errorf("options argument must be a plain object")
	}
	pv := obj.Get("profile")
	if !pv.IsUndefined() && !pv.IsNull() {
		if pv.Type() != js.TypeString {
			return opts, fmt.Errorf("option \"profile\" must be string")
		}
		switch strings.ToLower(strings.TrimSpace(pv.String())) {
		case "", "safe":
			opts.Profile = ruspell.ProfileSafe
		case "balanced":
			opts.Profile = ruspell.ProfileBalanced
		default:
			return opts, fmt.Errorf("unknown profile %q (expected \"safe\" or \"balanced\")", pv.String())
		}
	}

	boolFields := []struct {
		key string
		dst *bool
	}{
		{"disable_layout", &opts.DisableLayout},
		{"disable_ru_to_en_layout", &opts.DisableRUToENLayout},
		{"disable_typos", &opts.DisableTypos},
		{"disable_bigrams", &opts.DisableBigrams},
		{"disable_real_word_context", &opts.DisableRealWordContext},
		{"disable_segmentation", &opts.DisableSegmentation},
		{"disable_split", &opts.DisableSplit},
		{"disable_merge", &opts.DisableMerge},
		{"by_words", &opts.ByWords},
		{"check_digits", &opts.CheckDigits},
		{"check_urls", &opts.CheckURLs},
		{"check_roman_numerals", &opts.CheckRomanNumerals},
		{"ignore_uppercase", &opts.IgnoreUppercase},
		{"ignore_latin", &opts.IgnoreLatin},
		{"find_repeat_words", &opts.FindRepeatWords},
	}
	for _, bf := range boolFields {
		val, err := readOptBool(obj, bf.key)
		if err != nil {
			return opts, err
		}
		*bf.dst = val
	}
	return opts, nil
}

// parseTextAndOptions parses arguments for ruspellCall("fix"|"check", ...):
//   - ruspellCall("fix", textString) -> ALWAYS treats textString verbatim (even if it looks like JSON)
//   - ruspellCall("fix", textString, optionsObject) -> verbatim textString + typed options object
//   - ruspellCall("fix", {text: "...", profile: "balanced", ...}) -> explicit JS request object
func parseTextAndOptions(args []js.Value) (string, ruspell.Options, error) {
	defaultOpts := ruspell.Options{Profile: ruspell.ProfileSafe}
	if len(args) < 2 {
		return "", defaultOpts, fmt.Errorf("expected text string or request object")
	}
	arg1 := args[1]
	if arg1.Type() == js.TypeString {
		txt := arg1.String()
		if len(txt) > maxWasmTextBytes {
			return "", defaultOpts, fmt.Errorf("text length %d exceeds limit %d bytes", len(txt), maxWasmTextBytes)
		}
		if len(args) >= 3 && !args[2].IsUndefined() && !args[2].IsNull() {
			opts, err := parseOptionsObject(args[2])
			if err != nil {
				return "", defaultOpts, err
			}
			return txt, opts, nil
		}
		return txt, defaultOpts, nil
	}
	if isPlainJSObject(arg1) {
		tv := arg1.Get("text")
		if tv.Type() != js.TypeString {
			return "", defaultOpts, fmt.Errorf("request object must include string property \"text\"")
		}
		txt := tv.String()
		if len(txt) > maxWasmTextBytes {
			return "", defaultOpts, fmt.Errorf("text length %d exceeds limit %d bytes", len(txt), maxWasmTextBytes)
		}
		opts, err := parseOptionsObject(arg1)
		if err != nil {
			return "", defaultOpts, err
		}
		return txt, opts, nil
	}
	return "", defaultOpts, fmt.Errorf("expected string text or plain request object")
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
		if len(args) < 1 || !isPlainJSObject(args[0]) {
			return jsonResp(false, nil, "expected object mapping filename -> Uint8Array")
		}
		keys := js.Global().Get("Object").Call("keys", args[0])
		nKeys := keys.Length()
		if nKeys == 0 {
			eng = ruspell.New()
			return jsonResp(true, eng.Stats(), "")
		}
		if nKeys > maxWasmInitFiles {
			return jsonResp(false, nil, fmt.Sprintf("too many files in ruspellInit: %d > %d", nKeys, maxWasmInitFiles))
		}

		// Pass 1: validate types and enforce per-file and total byte budgets BEFORE allocating!
		type entrySpec struct {
			name string
			val  js.Value
			size int
		}
		specs := make([]entrySpec, nKeys)
		var totalBytes int64
		for i := 0; i < nKeys; i++ {
			k := keys.Index(i).String()
			v := args[0].Get(k)
			sz, err := validateUint8Array(v, maxWasmFileBytes)
			if err != nil {
				return jsonResp(false, nil, fmt.Sprintf("file %q: %s", k, err.Error()))
			}
			totalBytes += int64(sz)
			if totalBytes > maxWasmTotalInitBytes {
				return jsonResp(false, nil, fmt.Sprintf("total ruspellInit payload %d exceeds limit %d bytes", totalBytes, maxWasmTotalInitBytes))
			}
			specs[i] = entrySpec{name: k, val: v, size: sz}
		}

		// Pass 2: copy validated Uint8Array payloads into Go memory
		files := make(map[string][]byte, nKeys)
		for _, sp := range specs {
			files[sp.name] = copyCheckedBytes(sp.val, sp.size)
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
		if len(args) < 2 || args[0].Type() != js.TypeString {
			return jsonResp(false, nil, "expected (filename: string, data: Uint8Array)")
		}
		sz, err := validateUint8Array(args[1], maxWasmFileBytes)
		if err != nil {
			return jsonResp(false, nil, err.Error())
		}
		if err := eng.LoadTable(args[0].String(), copyCheckedBytes(args[1], sz)); err != nil {
			return jsonResp(false, nil, err.Error())
		}
		return jsonResp(true, eng.Stats(), "")
	}))

	js.Global().Set("ruspellCall", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 || args[0].Type() != js.TypeString {
			return jsonResp(false, nil, "expected (method: string, payload, [options])")
		}
		method := args[0].String()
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
			if len(args) < 2 || args[1].Type() != js.TypeString {
				return jsonResp(false, nil, "expected string text for fix_layout")
			}
			txt := args[1].String()
			if len(txt) > maxWasmTextBytes {
				return jsonResp(false, nil, fmt.Sprintf("text length %d exceeds limit %d bytes", len(txt), maxWasmTextBytes))
			}
			return jsonResp(true, eng.FixLayout(txt), "")
		case "fix":
			txt, opts, err := parseTextAndOptions(args)
			if err != nil {
				return jsonResp(false, nil, err.Error())
			}
			return jsonResp(true, eng.FixWithOptions(txt, opts), "")
		case "check":
			txt, opts, err := parseTextAndOptions(args)
			if err != nil {
				return jsonResp(false, nil, err.Error())
			}
			return jsonResp(true, eng.CheckWithOptions(txt, opts), "")
		case "in_vocab":
			if len(args) < 2 || args[1].Type() != js.TypeString {
				return jsonResp(false, nil, "expected string word for in_vocab")
			}
			word := args[1].String()
			if len(word) > maxWasmTextBytes {
				return jsonResp(false, nil, fmt.Sprintf("word length %d exceeds limit %d bytes", len(word), maxWasmTextBytes))
			}
			return jsonResp(true, eng.InVocab(word), "")
		case "with_whitelist":
			if len(args) < 2 {
				return jsonResp(false, nil, "expected string or string[] for with_whitelist")
			}
			var words []string
			if args[1].Type() == js.TypeString {
				payload := args[1].String()
				if len(payload) > maxWasmTextBytes {
					return jsonResp(false, nil, "whitelist payload exceeds size limit")
				}
				for _, ln := range strings.Split(payload, "\n") {
					w := strings.TrimSpace(ln)
					if w != "" && !strings.HasPrefix(w, "#") {
						words = append(words, w)
					}
				}
			} else if js.Global().Get("Array").Call("isArray", args[1]).Bool() {
				n := args[1].Length()
				for i := 0; i < n; i++ {
					el := args[1].Index(i)
					if el.Type() != js.TypeString {
						return jsonResp(false, nil, "with_whitelist array elements must be strings")
					}
					w := strings.TrimSpace(el.String())
					if w != "" && !strings.HasPrefix(w, "#") {
						words = append(words, w)
					}
				}
			} else {
				return jsonResp(false, nil, "expected string or string[] for with_whitelist")
			}
			eng = eng.WithWhitelist(words...)
			return jsonResp(true, eng.Stats(), "")
		case "with_overrides":
			if len(args) < 2 {
				return jsonResp(false, nil, "expected JSON string or object for with_overrides")
			}
			pairs := make(map[string]string)
			if args[1].Type() == js.TypeString {
				payload := args[1].String()
				if len(payload) > maxWasmTextBytes {
					return jsonResp(false, nil, "overrides payload exceeds size limit")
				}
				if err := json.Unmarshal([]byte(payload), &pairs); err != nil {
					return jsonResp(false, nil, "invalid overrides JSON: "+err.Error())
				}
			} else if isPlainJSObject(args[1]) {
				keys := js.Global().Get("Object").Call("keys", args[1])
				for i := 0; i < keys.Length(); i++ {
					k := keys.Index(i).String()
					v := args[1].Get(k)
					if v.Type() != js.TypeString {
						return jsonResp(false, nil, fmt.Sprintf("override value for %q must be string", k))
					}
					pairs[k] = v.String()
				}
			} else {
				return jsonResp(false, nil, "expected JSON string or plain object for with_overrides")
			}
			eng = eng.WithOverrides(pairs)
			return jsonResp(true, eng.Stats(), "")
		default:
			return jsonResp(false, nil, "unknown method: "+method)
		}
	}))

	select {}
}
