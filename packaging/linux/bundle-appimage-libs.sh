#!/bin/sh
# Bundle non-system shared libraries needed by the Linux binary into an
# AppDir so the AppImage runs on minimal systems (including AppImageHub's
# sandbox) without libxkbcommon-x11, wayland helpers, or Xcursor/Xfixes
# preinstalled.
#
# Libraries in AppImage's official excludelist (glibc, libstdc++, libEGL,
# libGL, libdrm, libX11, libxcb) are left to the host so GPU drivers and
# base X11 stay compatible. Bridge libraries that desktop hosts usually
# provide but minimal X11-only sandboxes omit (libwayland-client.so.0,
# libX11-xcb.so.1) go into per-library fallback directories that AppRun
# adds to LD_LIBRARY_PATH only when absent from the host ldconfig cache.
set -eu

bin="${1:?usage: bundle-appimage-libs.sh <binary> <appdir>}"
app="${2:?usage: bundle-appimage-libs.sh <binary> <appdir>}"

mkdir -p "$app/usr/lib"

is_host_only() {
  case "$1" in
    linux-vdso.so.*|ld-linux*.so.*|libc.so.*|libm.so.*|libdl.so.*|libpthread.so.*|librt.so.*|libresolv.so.*|libgcc_s.so.*|libstdc++.so.*|\
    libEGL.so.*|libGL.so.*|libGLES*.so.*|libGLdispatch.so.*|libGLX.so.*|libdrm.so.*|libvulkan.so.*|\
    libX11.so.*|libxcb.so.*|libxcb-dri2.so.*|libxcb-dri3.so.*|libXau.so.*|libXdmcp.so.*|libbsd.so.*|libmd.so.*)
      return 0
      ;;
    *)
      return 1
      ;;
  esac
}

is_fallback_only() {
  case "$1" in
    libwayland-client.so.*|libX11-xcb.so.*)
      return 0
      ;;
    *)
      return 1
      ;;
  esac
}

seen_file="$(mktemp)"
queue_file="$(mktemp)"
trap 'rm -f "$seen_file" "$queue_file"' EXIT

printf '%s\n' "$bin" > "$queue_file"

while [ -s "$queue_file" ]; do
  cur="$(head -n 1 "$queue_file")"
  tail -n +2 "$queue_file" > "$queue_file.next" && mv "$queue_file.next" "$queue_file"

  ldd "$cur" 2>/dev/null | while IFS= read -r line; do
    case "$line" in
      *"not found"*)
        echo "missing dependency while bundling $cur: $line" >&2
        exit 1
        ;;
      *" => /"*)
        soname="$(printf '%s\n' "$line" | awk '{print $1}')"
        path="$(printf '%s\n' "$line" | awk '{print $3}')"
        ;;
      *)
        continue
        ;;
    esac

    [ -n "$soname" ] && [ -f "$path" ] || continue
    if grep -qxF "$soname" "$seen_file" 2>/dev/null; then
      continue
    fi
    printf '%s\n' "$soname" >> "$seen_file"

    if is_host_only "$soname"; then
      continue
    fi

    if is_fallback_only "$soname"; then
      dest_dir="$app/usr/lib/fallback/$soname"
      mkdir -p "$dest_dir"
      cp -L "$path" "$dest_dir/$soname"
    else
      cp -L "$path" "$app/usr/lib/$soname"
    fi
    printf '%s\n' "$path" >> "$queue_file"
  done
done

for req in libxkbcommon-x11.so.0 libxkbcommon.so.0; do
  if [ ! -f "$app/usr/lib/$req" ]; then
    echo "expected $req in $app/usr/lib" >&2
    exit 1
  fi
done

echo "bundled AppImage libraries:"
find "$app/usr/lib" -type f | sort
