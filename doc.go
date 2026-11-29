// Package ruspell provides a fast, precision-first Russian spellchecker,
// keyboard-layout fixer (EN↔RU), and word-split/merge corrector built on
// a compact SymSpell delete-index, quantized n-gram language model (MPHF),
// ЙЦУКЕН/phonetic error model, and zero-harm guardrails for brands and codes.
//
// Zero external runtime dependencies; designed for native Go, Python ctypes wheels,
// streaming CLI, and browser WebAssembly (WASM).
package ruspell
