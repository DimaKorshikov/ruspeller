"""Custom setuptools build hook: builds libruspell C-shared library via Go into build_lib and bundles one copy of model/."""
from __future__ import annotations

import os
import platform
import re
import shutil
import struct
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


def normalize_arch(raw: str) -> str:
    low = raw.strip().lower()
    if low in ("x86_64", "amd64", "x64"):
        return "x86_64"
    if low in ("aarch64", "arm64"):
        return "aarch64"
    if low in ("i386", "i686", "x86", "win32"):
        return "x86"
    if low == "universal2":
        return "universal2"
    return low


def host_platform() -> tuple[str, str]:
    return platform.system(), normalize_arch(platform.machine())


_DISTUTILS_MACOS_PLAT_RE = re.compile(r"^macosx-\d+\.\d+-[A-Za-z0-9_]+$", re.IGNORECASE)


def parse_single_plat(tag: str) -> tuple[str, str]:
    """Parse one PEP 425 platform tag into canonical (target_os, target_arch)."""
    if not tag or any(ch.isspace() for ch in tag):
        raise RuntimeError(f"Invalid empty/whitespace platform tag component in {tag!r}")
    low = tag.lower()
    if low.startswith("win") or low in ("win32", "win_amd64", "win_arm64"):
        target_os = "Windows"
    elif low.startswith("macosx") or "darwin" in low:
        target_os = "Darwin"
    elif "linux" in low:
        target_os = "Linux"
    else:
        raise RuntimeError(f"Unsupported platform tag {tag!r}: cannot determine target OS")

    if target_os == "Darwin" and low.endswith("_universal2"):
        target_arch = "universal2"
    elif low.endswith(("_amd64", "_x86_64")):
        target_arch = "x86_64"
    elif low.endswith(("_arm64", "_aarch64")):
        target_arch = "aarch64"
    elif low == "win32" or low.endswith(("_i686", "_i386")):
        target_arch = "x86"
    else:
        raise RuntimeError(f"Unsupported platform tag {tag!r}: cannot determine target architecture")

    return target_os, target_arch


def target_platforms_from_plat(plat_name: str | None) -> tuple[str, set[str]]:
    """Resolve canonical (target_os, required_arches) from a single or dot-compressed PEP 425 platform tag."""
    if plat_name is None or plat_name == "":
        hos, harch = host_platform()
        return hos, {harch}
    if any(ch.isspace() for ch in plat_name):
        raise RuntimeError(f"Invalid whitespace in platform tag {plat_name!r}")
    parts = plat_name.split(".")
    if not parts or any(not p for p in parts):
        raise RuntimeError(f"Malformed platform tag {plat_name!r}: contains empty component")
    oses: set[str] = set()
    arches: set[str] = set()
    for part in parts:
        part_os, part_arch = parse_single_plat(part)
        oses.add(part_os)
        if part_arch == "universal2":
            arches.update(("x86_64", "aarch64"))
        else:
            arches.add(part_arch)
    if len(oses) != 1:
        raise RuntimeError(
            f"Platform tag {plat_name!r} mixes multiple operating systems: {sorted(oses)}"
        )
    return next(iter(oses)), arches


def target_platform_from_plat(plat_name: str | None) -> tuple[str, str]:
    """Resolve canonical (target_os, target_arch) for single-arch or universal2 callers."""
    target_os, arches = target_platforms_from_plat(plat_name)
    if len(arches) == 1:
        return target_os, next(iter(arches))
    if target_os == "Darwin" and arches == {"x86_64", "aarch64"}:
        return target_os, "universal2"
    raise RuntimeError(
        f"Platform tag {plat_name!r} spans multiple architectures for {target_os}: {sorted(arches)}"
    )


def target_os_from_plat(plat_name: str | None) -> str:
    """Resolve target OS ('Windows', 'Darwin', 'Linux') from RUSPELL_PLAT_NAME or host OS."""
    return target_platforms_from_plat(plat_name)[0]


def shared_lib_name(target_os: str | None = None) -> str:
    sys_name = target_os or platform.system()
    if sys_name == "Darwin":
        return "libruspell.dylib"
    if sys_name == "Windows":
        return "ruspell.dll"
    return "libruspell.so"


def detect_binary_arches(path: Path, target_os: str) -> set[str]:
    """Validate binary suffix + container header for target_os and return contained CPU architectures."""
    if not path.is_file():
        raise RuntimeError(f"Native library is missing: {path}")
    size = path.stat().st_size

    if target_os == "Windows":
        if path.suffix.lower() != ".dll" or size < 64:
            raise RuntimeError(
                f"Native library ({path}) is not a valid Windows PE .dll for target OS Windows"
            )
        with path.open("rb") as f:
            dos = f.read(64)
            if dos[:2] != b"MZ":
                raise RuntimeError(
                    f"Native library ({path}) is not a valid Windows PE .dll for target OS Windows"
                )
            pe_offset = struct.unpack("<I", dos[0x3C:0x40])[0]
            if pe_offset + 6 > size:
                raise RuntimeError(
                    f"Native library ({path}) has invalid Windows PE header offset {pe_offset}"
                )
            f.seek(pe_offset)
            pe_hdr = f.read(6)
        if pe_hdr[:4] != b"PE\x00\x00":
            raise RuntimeError(
                f"Native library ({path}) is not a valid Windows PE .dll for target OS Windows"
            )
        machine = struct.unpack("<H", pe_hdr[4:6])[0]
        pe_map = {0x8664: "x86_64", 0xAA64: "aarch64", 0x014C: "x86"}
        if machine not in pe_map:
            raise RuntimeError(
                f"Native library ({path}) has unsupported Windows PE machine 0x{machine:04x}"
            )
        return {pe_map[machine]}

    if target_os == "Darwin":
        if path.suffix.lower() != ".dylib" or size < 8:
            raise RuntimeError(
                f"Native library ({path}) is not a valid macOS Mach-O .dylib for target OS Darwin"
            )
        cpu_map = {0x01000007: "x86_64", 0x0100000C: "aarch64", 0x00000007: "x86"}
        with path.open("rb") as f:
            hdr = f.read(8)
            magic = hdr[:4]
            if magic in (b"\xcf\xfa\xed\xfe", b"\xce\xfa\xed\xfe"):
                cputype = struct.unpack("<I", hdr[4:8])[0]
                if cputype not in cpu_map:
                    raise RuntimeError(
                        f"Native library ({path}) has unsupported Mach-O cputype 0x{cputype:08x}"
                    )
                return {cpu_map[cputype]}
            if magic in (b"\xfe\xed\xfa\xcf", b"\xfe\xed\xfa\xce"):
                cputype = struct.unpack(">I", hdr[4:8])[0]
                if cputype not in cpu_map:
                    raise RuntimeError(
                        f"Native library ({path}) has unsupported Mach-O cputype 0x{cputype:08x}"
                    )
                return {cpu_map[cputype]}
            if magic in (b"\xca\xfe\xba\xbe", b"\xca\xfe\xba\xbf"):
                stride = 20 if magic == b"\xca\xfe\xba\xbe" else 32
                nfat = struct.unpack(">I", hdr[4:8])[0]
                if nfat < 1 or nfat > 16 or 8 + nfat * stride > size:
                    raise RuntimeError(
                        f"Native library ({path}) has invalid Mach-O fat header (nfat={nfat})"
                    )
                arches: set[str] = set()
                for idx in range(nfat):
                    f.seek(8 + idx * stride)
                    cputype = struct.unpack(">I", f.read(4))[0]
                    if cputype in cpu_map:
                        arches.add(cpu_map[cputype])
                if not arches:
                    raise RuntimeError(
                        f"Native library ({path}) contains no supported Mach-O architectures"
                    )
                return arches
        raise RuntimeError(
            f"Native library ({path}) is not a valid macOS Mach-O .dylib for target OS Darwin"
        )

    # Linux ELF
    if path.suffix.lower() != ".so" or size < 20:
        raise RuntimeError(
            f"Native library ({path}) is not a valid Linux ELF .so for target OS Linux"
        )
    with path.open("rb") as f:
        hdr = f.read(20)
    if hdr[:4] != b"\x7fELF":
        raise RuntimeError(
            f"Native library ({path}) is not a valid Linux ELF .so for target OS Linux"
        )
    ei_class = hdr[4]
    ei_data = hdr[5]
    if ei_data == 1:
        endian = "<"
    elif ei_data == 2:
        endian = ">"
    else:
        raise RuntimeError(f"Native library ({path}) has invalid ELF endianness {ei_data}")
    e_machine = struct.unpack(endian + "H", hdr[18:20])[0]
    elf_map = {(2, 62): "x86_64", (2, 183): "aarch64", (1, 3): "x86"}
    key = (ei_class, e_machine)
    if key not in elf_map:
        raise RuntimeError(
            f"Native library ({path}) has unsupported Linux ELF class/machine ({ei_class}, {e_machine})"
        )
    return {elf_map[key]}


def validate_prebuilt_binary(
    path: Path, target_os: str, required_arches: str | set[str] | None = None
) -> None:
    """Verify that a shared library matches target_os and every required CPU architecture."""
    arches = detect_binary_arches(path, target_os)
    if not required_arches:
        return
    if isinstance(required_arches, str):
        needed = {"x86_64", "aarch64"} if required_arches == "universal2" else {required_arches}
    else:
        needed = set()
        for item in required_arches:
            if item == "universal2":
                needed.update(("x86_64", "aarch64"))
            else:
                needed.add(item)
    if not needed.issubset(arches):
        raise RuntimeError(
            f"Native library ({path}) architecture mismatch for {target_os}/{sorted(needed)}: "
            f"found {sorted(arches)}"
        )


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
        plat_override = os.environ.get("RUSPELL_PLAT_NAME")
        host_os, host_arch = host_platform()
        target_os, required_arches = target_platforms_from_plat(plat_override)
        # Support cross-architecture CGO builds (e.g. conda-forge osx-64 -> osx-arm64)
        # when GOARCH is set explicitly without RUSPELL_PLAT_NAME/RUSPELL_PREBUILT_LIB.
        goarch_env = os.environ.get("GOARCH", "").strip()
        cross_go_build = (
            not plat_override
            and not os.environ.get("RUSPELL_PREBUILT_LIB")
            and bool(goarch_env)
            and normalize_arch(goarch_env) != host_arch
        )
        if cross_go_build:
            required_arches = {normalize_arch(goarch_env)}
        lib_name = shared_lib_name(target_os)
        go_bin = find_go_binary()
        target_pkg_dir = PKG_DIR if self.editable_mode else (Path(self.build_lib) / "ruspell")
        target_pkg_dir.mkdir(parents=True, exist_ok=True)
        out_lib = target_pkg_dir / lib_name

        # Prevent stale shared libraries from another OS/build from leaking into the wheel
        if not self.editable_mode:
            for stale in ("libruspell.so", "libruspell.dylib", "ruspell.dll", "libruspell.dll"):
                p = target_pkg_dir / stale
                if p.is_file() and stale != lib_name:
                    p.unlink()

        prebuilt = os.environ.get("RUSPELL_PREBUILT_LIB")
        if prebuilt:
            prebuilt_path = Path(prebuilt)
            validate_prebuilt_binary(prebuilt_path, target_os, required_arches)
            if prebuilt_path.resolve() != out_lib.resolve():
                shutil.copy2(prebuilt_path, out_lib)
        elif not cross_go_build and (target_os != host_os or required_arches != {host_arch}):
            raise RuntimeError(
                f"RUSPELL_PLAT_NAME={plat_override!r} targets {target_os}/{sorted(required_arches)}, "
                f"which differs from host {host_os}/{host_arch}. "
                f"Provide a matching {lib_name} via RUSPELL_PREBUILT_LIB or build natively on {target_os}/{sorted(required_arches)}."
            )
        elif go_bin and (ROOT / "capi" / "capi.go").is_file():
            # On Windows (win_amd64), statically link libgcc into ruspell.dll so the wheel
            # runs cleanly without MinGW/MSYS runtime DLLs on PATH.
            ldflags = '-s -w -extldflags "-static-libgcc"' if target_os == "Windows" else "-s -w"
            build_env = os.environ.copy()
            build_env["CGO_ENABLED"] = "1"
            subprocess.check_call(
                [
                    go_bin,
                    "build",
                    "-trimpath",
                    "-buildvcs=false",
                    "-buildmode=c-shared",
                    f"-ldflags={ldflags}",
                    "-o",
                    str(out_lib),
                    "./capi",
                ],
                cwd=str(ROOT),
                env=build_env,
            )
            hdr = out_lib.with_suffix(".h")
            if hdr.exists():
                hdr.unlink()
        elif (PKG_DIR / lib_name).is_file():
            validate_prebuilt_binary(PKG_DIR / lib_name, target_os, required_arches)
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
        # Always verify both OS format and CPU architecture(s) of the final built/copied library.
        validate_prebuilt_binary(out_lib, target_os, required_arches)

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
            self._explicit_plat_name: str | None = self.plat_name
            super().finalize_options()
            self.root_is_pure = False

        def get_tag(self) -> tuple[str, str, str]:
            _, _, plat = super().get_tag()
            override = os.environ.get("RUSPELL_PLAT_NAME")
            if override is not None and override != "":
                plat = override
            elif self._explicit_plat_name:
                raw = self._explicit_plat_name
                if any(ch.isspace() for ch in raw):
                    raise RuntimeError(f"Invalid whitespace in --plat-name {raw!r}")
                # Preserve PEP 425 dot-compressed multi-platform tags passed via --plat-name
                # (setuptools' super().get_tag() replaces '.' with '_'), while keeping distutils
                # single-platform macOS names like "macosx-11.0-arm64" normalized by super().
                if not _DISTUTILS_MACOS_PLAT_RE.match(raw):
                    plat = raw.lower().replace("-", "_")
            target_platforms_from_plat(plat)
            return "py3", "none", plat

        def run(self) -> None:
            if not self.skip_build:
                self.run_command("build")
            _, _, plat = self.get_tag()
            tag_os, required_arches = target_platforms_from_plat(plat)
            build_py_cmd = self.get_finalized_command("build_py")
            expected_lib = Path(build_py_cmd.build_lib) / "ruspell" / shared_lib_name(tag_os)
            validate_prebuilt_binary(expected_lib, tag_os, required_arches)
            super().run()

    cmdclass["bdist_wheel"] = bdist_wheel


class BinaryDistribution(Distribution):
    """Mark distribution as platform-specific so libruspell and model/ land in platlib root."""

    def has_ext_modules(self) -> bool:
        return True


setup(cmdclass=cmdclass, distclass=BinaryDistribution)
