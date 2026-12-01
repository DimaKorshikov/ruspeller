"""Custom setuptools build hook: builds libruspell C-shared library via Go into build_lib and bundles one copy of model/."""
from __future__ import annotations

import os
import platform
import shutil
import subprocess
from pathlib import Path
from setuptools import Distribution, setup
from setuptools.command.build_py import build_py as _build_py

try:
    from setuptools.command.bdist_wheel import bdist_wheel as _bdist_wheel
except ImportError:  # pragma: no cover - setuptools < 70 fallback
    try:
        from wheel.bdist_wheel import bdist_wheel as _bdist_wheel
    except ImportError:
        _bdist_wheel = None

ROOT = Path(__file__).resolve().parent
PKG_DIR = ROOT / "python" / "ruspell"

MODEL_BUNDLE_FILES = (
    "unigrams.tsv.gz",
    "valid_words.fc.gz",
    "bigrams.tsv.gz",
    "manifest.json",
    "LICENSE",
)


def shared_lib_name() -> str:
    sys_name = platform.system()
    if sys_name == "Darwin":
        return "libruspell.dylib"
    if sys_name == "Windows":
        return "ruspell.dll"
    return "libruspell.so"


def find_go_binary() -> str | None:
    env_go = os.environ.get("GO")
    if env_go and Path(env_go).is_file():
        return env_go
    found = shutil.which("go")
    if found:
        return found
    local_go = Path.home() / ".local" / "bin" / "go"
    if local_go.is_file():
        return str(local_go)
    return None


class build_py(_build_py):
    def run(self) -> None:
        super().run()
        lib_name = shared_lib_name()
        go_bin = find_go_binary()
        target_pkg_dir = PKG_DIR if self.editable_mode else (Path(self.build_lib) / "ruspell")
        target_pkg_dir.mkdir(parents=True, exist_ok=True)
        out_lib = target_pkg_dir / lib_name

        if go_bin and (ROOT / "capi" / "capi.go").is_file():
            subprocess.check_call(
                [
                    go_bin,
                    "build",
                    "-trimpath",
                    "-buildvcs=false",
                    "-buildmode=c-shared",
                    "-ldflags=-s -w",
                    "-o",
                    str(out_lib),
                    "./capi",
                ],
                cwd=str(ROOT),
            )
            hdr = out_lib.with_suffix(".h")
            if hdr.exists():
                hdr.unlink()
        elif (PKG_DIR / lib_name).is_file():
            if not self.editable_mode:
                shutil.copy2(PKG_DIR / lib_name, out_lib)
        else:
            raise RuntimeError(
                f"Cannot build ruspell native library ({lib_name}): Go compiler not found "
                f"and no prebuilt library exists at {PKG_DIR / lib_name}. "
                "Install Go >= 1.23 or set GO=/path/to/go."
            )

        if not out_lib.is_file() or out_lib.stat().st_size == 0:
            raise RuntimeError(f"Expected compiled native library at {out_lib}, but it is missing or empty.")

        # Bundle exactly ONE copy of model/ into build_lib for wheel/install (never duplicate into Go binary!)
        if not self.editable_mode:
            pkg_model = target_pkg_dir / "model"
            pkg_model.mkdir(parents=True, exist_ok=True)
            missing: list[str] = []
            for fname in MODEL_BUNDLE_FILES:
                src = ROOT / "model" / fname
                if not src.is_file():
                    missing.append(str(src))
                    continue
                shutil.copy2(src, pkg_model / fname)
            if missing:
                raise FileNotFoundError(
                    "Missing required ruspell model files for distribution bundle: " + ", ".join(missing)
                )


cmdclass: dict[str, type] = {"build_py": build_py}
if _bdist_wheel is not None:
    class bdist_wheel(_bdist_wheel):  # type: ignore[misc]
        """Always emit a platform-specific py3-none-<plat> wheel tag (bundles native libruspell)."""

        def finalize_options(self) -> None:
            super().finalize_options()
            self.root_is_pure = False

        def get_tag(self) -> tuple[str, str, str]:
            _, _, plat = super().get_tag()
            return "py3", "none", plat

    cmdclass["bdist_wheel"] = bdist_wheel


class BinaryDistribution(Distribution):
    """Mark distribution as platform-specific so libruspell and model/ land in platlib root."""

    def has_ext_modules(self) -> bool:
        return True


setup(cmdclass=cmdclass, distclass=BinaryDistribution)
