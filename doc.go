// Package ruspell provides a fast, zero-dependency, Zero-Harm (precision-first)
// Russian spellchecker and EN↔RU keyboard layout fixer built on GC-pointer-free
// byte arenas, a 48-bit radix valid-word shield (3M+ canonical Russian forms),
// prefix-indexed SymSpell, and a weighted ЙЦУКЕН + Russian phonetic error model.
//
// Import path:
//
//	import "github.com/DimaKorshikov/ruspeller"
//
// Zero-Harm guardrails automatically preserve URLs, emails, hashtags, digits with
// units, SKUs, Roman numerals, global Latin brands, acronyms, mid-sentence proper
// nouns, and custom domain whitelists layered via zero-copy WithWhitelist/WithWhitelistBytes
// and WithOverrides/WithOverridesBytes.
//
// Part of the open Russian NLP ecosystem: https://rulemma.ru/
// (online tools: https://rulemma.ru/tools/, HTTP API: https://rulemma.ru/api/,
// Python wheels on PyPI: https://pypi.org/project/ruspell/).
package ruspell
