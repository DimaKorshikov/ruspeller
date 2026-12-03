/*
 * Real C consumer integration test for capi/libruspell.h and libruspell.so.
 * Compiled with: gcc -Wall -Wextra -Werror -pthread tests/capi_consumer_test.c -I capi -L python/ruspell -lruspell -Wl,-rpath,python/ruspell -o bin/capi_consumer_test
 */
#include "libruspell.h"

#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

static void die(const char *msg) {
    char *err = ruspell_last_error();
    fprintf(stderr, "[capi_test] FAIL: %s (last_error=%s)\n", msg, err ? err : "(null)");
    ruspell_free_str(err);
    exit(1);
}

static void assert_eq_bytes(const char *label, const char *got, size_t got_len, const char *want, size_t want_len) {
    if (got_len != want_len || (want_len > 0 && memcmp(got, want, want_len) != 0)) {
        fprintf(stderr, "[capi_test] FAIL %s: got_len=%zu want_len=%zu got='%.*s' want='%.*s'\n",
                label, got_len, want_len, (int)got_len, got ? got : "", (int)want_len, want);
        exit(1);
    }
}

static void write_u32_le(unsigned char *dst, uint32_t v) {
    dst[0] = (unsigned char)(v & 0xFFu);
    dst[1] = (unsigned char)((v >> 8) & 0xFFu);
    dst[2] = (unsigned char)((v >> 16) & 0xFFu);
    dst[3] = (unsigned char)((v >> 24) & 0xFFu);
}

static uint32_t read_u32_le(const unsigned char *src) {
    return (uint32_t)src[0]
         | ((uint32_t)src[1] << 8)
         | ((uint32_t)src[2] << 16)
         | ((uint32_t)src[3] << 24);
}

struct stress_arg {
    int64_t handle;
    int iters;
};

static void *stress_worker(void *arg) {
    struct stress_arg *a = (struct stress_arg *)arg;
    const char *sample = "ghbdtn, купитьтелефон и лампа 60 ват";
    size_t slen = strlen(sample);
    for (int i = 0; i < a->iters; i++) {
        char *out = NULL;
        size_t out_len = 0;
        int rc = ruspell_fix(a->handle, sample, slen, 0, &out, &out_len);
        if (rc == RUSPELL_OK) {
            ruspell_free_str(out);
        } else if (rc == RUSPELL_ERR_INVALID_HANDLE) {
            /* Expected once another thread frees the handle */
            if (out != NULL || out_len != 0) {
                die("non-null output on invalid handle");
            }
        } else {
            die("unexpected status code in concurrent fix/free stress");
        }
    }
    return NULL;
}

int main(int argc, char **argv) {
    const char *model_dir = (argc > 1) ? argv[1] : "model";

    /* 1. ABI and version check before any other call */
    if (ruspell_abi_version() != RUSPELL_ABI_VERSION) {
        die("ABI version mismatch");
    }
    char *ver = ruspell_version();
    if (!ver || strlen(ver) == 0) {
        die("empty ruspell_version()");
    }
    printf("[capi_test] libruspell version=%s abi=%d\n", ver, ruspell_abi_version());
    ruspell_free_str(ver);

    /* 2. Layout-only engine without model */
    int64_t h_thin = ruspell_new();
    if (h_thin <= 0) die("ruspell_new() failed");
    {
        const char *in = "ghbdtn vbh";
        const char *want = "привет мир";
        char *out = NULL;
        size_t out_len = 0;
        if (ruspell_fix_layout(h_thin, in, strlen(in), &out, &out_len) != RUSPELL_OK) {
            die("ruspell_fix_layout failed");
        }
        assert_eq_bytes("layout_thin", out, out_len, want, strlen(want));
        ruspell_free_str(out);
    }
    ruspell_free_engine(h_thin);
    ruspell_free_engine(h_thin); /* idempotent double free */

    /* 3. Load full production model */
    int64_t h = ruspell_load(model_dir, strlen(model_dir));
    if (h <= 0) die("ruspell_load(model) failed");

    /* 4. Stats JSON introspection */
    {
        char *stats = NULL;
        size_t slen = 0;
        if (ruspell_stats_json(h, &stats, &slen) != RUSPELL_OK || !stats || slen == 0) {
            die("ruspell_stats_json failed");
        }
        if (!strstr(stats, "\"abi_version\":1") || !strstr(stats, "\"bigrams\":500000")) {
            die("stats JSON missing expected abi_version or bigrams=500000");
        }
        ruspell_free_str(stats);
    }

    /* 5. Embedded NUL preservation (must NOT truncate at '\0'!) */
    {
        const char embedded[] = "купитьтелефон\0лампа 60 ват";
        const size_t emb_len = sizeof(embedded) - 1;
        const char want[] = "купить телефон\0лампа 60 ватт";
        const size_t want_len = sizeof(want) - 1;
        char *out = NULL;
        size_t out_len = 0;
        if (ruspell_fix(h, embedded, emb_len, 0, &out, &out_len) != RUSPELL_OK) {
            die("ruspell_fix with embedded NUL failed");
        }
        assert_eq_bytes("embedded_nul", out, out_len, want, want_len);
        ruspell_free_str(out);
    }

    /* 6. Invalid UTF-8 rejected cleanly with RUSPELL_ERR_UTF8 */
    {
        const char bad_utf8[3] = { (char)0xFF, (char)0xFE, 'a' };
        char *out = NULL;
        size_t out_len = 99;
        int rc = ruspell_fix(h, bad_utf8, sizeof(bad_utf8), 0, &out, &out_len);
        if (rc != RUSPELL_ERR_UTF8 || out != NULL || out_len != 0) {
            die("invalid UTF-8 did not return RUSPELL_ERR_UTF8 with cleared outputs");
        }
    }

    /* 7. Cross-language coordinate check: emoji + newline + multibyte Cyrillic */
    {
        const char *emoji_text = "\xF0\x9F\x9A\x80 Старт\nкупитьтелефон";
        char *json_out = NULL;
        size_t json_len = 0;
        if (ruspell_check_json(h, emoji_text, strlen(emoji_text), 0, &json_out, &json_len) != RUSPELL_OK) {
            die("ruspell_check_json failed");
        }
        /* "🚀 Старт\n" = 8 runes (pos=8), 9 UTF-16 code units (🚀 takes 2 -> utf16_pos=9), 16 UTF-8 bytes */
        if (!strstr(json_out, "\"pos\":8") ||
            !strstr(json_out, "\"utf16_pos\":9") ||
            !strstr(json_out, "\"byte_start\":16") ||
            !strstr(json_out, "\"corrected\":\"купить телефон\"")) {
            fprintf(stderr, "[capi_test] unexpected check JSON: %s\n", json_out);
            die("emoji/newline/cyrillic coordinate mismatch");
        }
        ruspell_free_str(json_out);
    }

    /* 8. Zero-copy whitelist + overrides JSON */
    {
        const char *wl = "макита\nсяоми\n";
        int64_t h_wl = ruspell_with_whitelist(h, wl, strlen(wl));
        if (h_wl <= 0) die("ruspell_with_whitelist failed");

        const char *ov = "{\"ушм\": \"болгарка\"}";
        int64_t h_ov = ruspell_with_overrides_json(h_wl, ov, strlen(ov));
        if (h_ov <= 0) die("ruspell_with_overrides_json failed");

        const char *in = "купить макита и ушм";
        const char *want = "купить макита и болгарка";
        char *out = NULL;
        size_t out_len = 0;
        if (ruspell_fix(h_ov, in, strlen(in), 0, &out, &out_len) != RUSPELL_OK) {
            die("ruspell_fix on overlay handle failed");
        }
        assert_eq_bytes("overlay_fix", out, out_len, want, strlen(want));
        ruspell_free_str(out);
        ruspell_free_engine(h_ov);
        ruspell_free_engine(h_wl);
    }

    /* 9. Framed binary batch (including multiline & NUL item) */
    {
        const char item0[] = "купитьтелефон\nвообщем незнаю";
        const char item1[] = "привет\0лампа 60 ват";
        const size_t len0 = sizeof(item0) - 1;
        const size_t len1 = sizeof(item1) - 1;
        size_t total = 4 + 4 + len0 + 4 + len1;
        unsigned char *buf = (unsigned char *)malloc(total);
        if (!buf) die("malloc failed");
        size_t pos = 0;
        write_u32_le(buf + pos, 2); pos += 4;
        write_u32_le(buf + pos, (uint32_t)len0); pos += 4;
        memcpy(buf + pos, item0, len0); pos += len0;
        write_u32_le(buf + pos, (uint32_t)len1); pos += 4;
        memcpy(buf + pos, item1, len1); pos += len1;

        char *out = NULL;
        size_t out_len = 0;
        if (ruspell_fix_batch_framed(h, (const char *)buf, total, 0, 2, &out, &out_len) != RUSPELL_OK) {
            die("ruspell_fix_batch_framed failed");
        }
        free(buf);
        if (out_len < 4 || read_u32_le((const unsigned char *)out) != 2) {
            die("bad batch output count");
        }
        size_t rpos = 4;
        uint32_t olen0 = read_u32_le((const unsigned char *)out + rpos); rpos += 4;
        const char want0[] = "купить телефон\nв общем не знаю";
        assert_eq_bytes("batch_item0", out + rpos, olen0, want0, sizeof(want0) - 1);
        rpos += olen0;
        uint32_t olen1 = read_u32_le((const unsigned char *)out + rpos); rpos += 4;
        const char want1[] = "привет\0лампа 60 ватт";
        assert_eq_bytes("batch_item1", out + rpos, olen1, want1, sizeof(want1) - 1);
        ruspell_free_str(out);
    }

    /* 10. Concurrent fix + free_engine thread safety stress */
    {
        int64_t h_stress = ruspell_with_whitelist(h, "брендик\n", 15);
        if (h_stress <= 0) die("create stress handle failed");
        pthread_t threads[4];
        struct stress_arg arg = { .handle = h_stress, .iters = 60 };
        for (int i = 0; i < 4; i++) {
            if (pthread_create(&threads[i], NULL, stress_worker, &arg) != 0) {
                die("pthread_create failed");
            }
        }
        /* Free handle mid-flight while worker threads are calling ruspell_fix */
        ruspell_free_engine(h_stress);
        for (int i = 0; i < 4; i++) {
            pthread_join(threads[i], NULL);
        }
    }

    /* 11. ruspell_with_options changes fingerprint, and workers <= 0 uses auto parallelism */
    {
        char *s_safe = NULL, *s_bal = NULL;
        size_t l_safe = 0, l_bal = 0;
        int64_t h_bal = ruspell_with_options(h, RUSPELL_OPT_PROFILE_BALANCED);
        if (h_bal <= 0) die("ruspell_with_options failed");
        if (ruspell_stats_json(h, &s_safe, &l_safe) != RUSPELL_OK) die("stats safe failed");
        if (ruspell_stats_json(h_bal, &s_bal, &l_bal) != RUSPELL_OK) die("stats bal failed");
        if (l_safe == l_bal && memcmp(s_safe, s_bal, l_safe) == 0) {
            die("ruspell_with_options(BALANCED) produced identical stats/fingerprint");
        }
        ruspell_free_str(s_safe);
        ruspell_free_str(s_bal);
        ruspell_free_engine(h_bal);

        /* workers = -1 must be accepted as auto parallelism per libruspell.h */
        unsigned char bbuf[8];
        write_u32_le(bbuf, 0);
        char *bout = NULL;
        size_t blen = 0;
        if (ruspell_fix_batch_framed(h, (const char *)bbuf, 4, 0, -1, &bout, &blen) != RUSPELL_OK) {
            die("ruspell_fix_batch_framed with workers=-1 failed");
        }
        ruspell_free_str(bout);
    }

    /* 12. Thread-local ruspell_last_error isolation across pthreads */
    {
        char *out = NULL;
        size_t out_len = 0;
        int rc = ruspell_fix(9999999, "abc", 3, 0, &out, &out_len);
        if (rc != RUSPELL_ERR_INVALID_HANDLE) die("expected invalid handle error");

        /* Run a successful call on another pthread; it MUST NOT clobber main thread's TLS error */
        pthread_t other;
        struct stress_arg oarg = { .handle = h, .iters = 10 };
        if (pthread_create(&other, NULL, stress_worker, &oarg) != 0) die("pthread_create failed");
        pthread_join(other, NULL);

        char *err = ruspell_last_error();
        if (!err || !strstr(err, "invalid ruspell handle")) {
            fprintf(stderr, "[capi_test] TLS last_error clobbered: '%s'\n", err ? err : "(null)");
            ruspell_free_str(err);
            exit(1);
        }
        ruspell_free_str(err);
    }

    /* 13. ruspell_in_vocab + in_vocab field in ruspell_check_json */
    {
        const char *w_valid = "фитинговых";
        const char *w_single = "в";
        const char *w_oov = "овочные";
        if (ruspell_in_vocab(h, w_valid, strlen(w_valid)) != 1) die("in_vocab(фитинговых) != 1");
        if (ruspell_in_vocab(h, w_single, strlen(w_single)) != 1) die("in_vocab(в) != 1");
        if (ruspell_in_vocab(h, w_oov, strlen(w_oov)) != 0) die("in_vocab(овочные) != 0");
        if (ruspell_in_vocab(h, "", 0) != 0) die("in_vocab(empty) != 0");
        if (ruspell_in_vocab(h, NULL, 0) != 0) die("in_vocab(NULL, 0) != 0");
        if (ruspell_in_vocab(h, NULL, 4) != RUSPELL_ERR_INVALID_ARG) die("in_vocab(NULL, 4) expected INVALID_ARG");
        if (ruspell_in_vocab(9999999, w_valid, strlen(w_valid)) != RUSPELL_ERR_INVALID_HANDLE) {
            die("in_vocab(invalid handle) expected INVALID_HANDLE");
        }
        const char bad_utf8[2] = { (char)0xff, (char)0xfe };
        if (ruspell_in_vocab(h, bad_utf8, 2) != RUSPELL_ERR_UTF8) die("in_vocab(bad utf8) expected ERR_UTF8");

        const char *wl_word = "квазибренд";
        int64_t h_wl = ruspell_with_whitelist(h, wl_word, strlen(wl_word));
        if (h_wl <= 0) die("ruspell_with_whitelist failed in check 13");
        if (ruspell_in_vocab(h_wl, wl_word, strlen(wl_word)) != 1) die("in_vocab(whitelisted) != 1");
        if (ruspell_in_vocab(h, wl_word, strlen(wl_word)) != 0) die("base handle mutated by whitelist");
        ruspell_free_engine(h_wl);

        char *j_oov = NULL, *j_ctx = NULL;
        size_t l_oov = 0, l_ctx = 0;
        const char *s_oov = "овочные консервы";
        const char *s_ctx = "лампа 60 ват";
        if (ruspell_check_json(h, s_oov, strlen(s_oov), 0, &j_oov, &l_oov) != RUSPELL_OK) {
            die("ruspell_check_json(овочные консервы) failed");
        }
        if (!strstr(j_oov, "\"in_vocab\":false")) die("check_json missing \"in_vocab\":false for OOV typo");
        ruspell_free_str(j_oov);

        if (ruspell_check_json(h, s_ctx, strlen(s_ctx), 0, &j_ctx, &l_ctx) != RUSPELL_OK) {
            die("ruspell_check_json(лампа 60 ват) failed");
        }
        if (!strstr(j_ctx, "\"in_vocab\":true")) die("check_json missing \"in_vocab\":true for contextual edit");
        ruspell_free_str(j_ctx);
    }

    ruspell_free_engine(h);
    printf("[capi_test] ALL 13 C-ABI CHECKS PASSED!\n");
    return 0;
}
