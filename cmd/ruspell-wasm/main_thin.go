//go:build js && wasm && wasm_thin

// Thin WebAssembly entry point for ruspell: EN↔RU keyboard layout repair and Zero-Harm
// guardrails with zero embedded model files (designed for instant startup in browser tools).
//
// Build:
//
//	GOOS=js GOARCH=wasm go build -trimpath -tags wasm_thin -ldflags="-s -w" -o bin/ruspell-thin.wasm ./cmd/ruspell-wasm
package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/DimaKorshikov/ruspeller"
)

func jsonResp(ok bool, data any, errMsg string) string {
	type resp struct {
		OK    bool   `json:"ok"`
		Data  any    `json:"data,omitempty"`
		Error string `json:"error,omitempty"`
	}
	b, _ := json.Marshal(resp{OK: ok, Data: data, Error: errMsg})
	return string(b)
}

func main() {
	eng := ruspell.New()

	js.Global().Set("ruspellVersion", js.FuncOf(func(this js.Value, args []js.Value) any {
		return ruspell.Version
	}))

	js.Global().Set("ruspellProfile", js.FuncOf(func(this js.Value, args []js.Value) any {
		return "thin"
	}))

	js.Global().Set("ruspellFixLayout", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 || args[0].Type() != js.TypeString {
			return jsonResp(false, nil, "expected string text argument")
		}
		return jsonResp(true, eng.FixLayout(args[0].String()), "")
	}))

	js.Global().Set("ruspellCall", js.FuncOf(func(this js.Value, args []js.Value) any {
		if len(args) < 1 || args[0].Type() != js.TypeString {
			return jsonResp(false, nil, "expected (method: string, payload)")
		}
		method := args[0].String()
		switch method {
		case "version":
			return jsonResp(true, map[string]any{
				"version": ruspell.Version,
				"profile": "thin",
			}, "")
		case "fix_layout":
			if len(args) < 2 || args[1].Type() != js.TypeString {
				return jsonResp(false, nil, "expected string text for fix_layout")
			}
			return jsonResp(true, eng.FixLayout(args[1].String()), "")
		default:
			return jsonResp(false, nil, "unsupported method in thin profile: "+method)
		}
	}))

	select {}
}
