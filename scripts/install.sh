#!/bin/sh

set -e


setup_colors() {
    if [ -t 1 ]; then
        RED='\033[0;31m'
        GREEN='\033[0;32m'
        YELLOW='\033[0;33m'
        BOLD='\033[1m'
        RESET='\033[0m'
    else
        RED=''
        GREEN=''
        YELLOW=''
        BOLD=''
        RESET=''
    fi
}


info()    { printf "${GREEN}[INFO]${RESET}  %b\n" "$*"; }
warn()    { printf "${YELLOW}[WARN]${RESET}  %b\n" "$*"; }
error()   { printf "${RED}[ERROR]${RESET} %b\n" "$*" >&2; }
fatal()   { error "$@"; exit 1; }


detect_os() {
    os="$(uname -s | tr '[:upper:]' '[:lower:]')"
    case "$os" in
        linux)  OS="linux" ;;
        darwin) OS="darwin" ;;
        *)      fatal "Unsupported operating system: $os" ;;
    esac
}

detect_arch() {
    arch="$(uname -m)"
    case "$arch" in
        x86_64)         ARCH="amd64" ;;
        amd64)          ARCH="amd64" ;;
        aarch64|arm64)  ARCH="arm64" ;;
        *)              fatal "Unsupported architecture: $arch" ;;
    esac
}


parse_args() {
    INSTALL_DIR="${HOME}/.local/bin"

    while [ $# -gt 0 ]; do
        case "$1" in
            --install-dir)
                if [ -z "${2:-}" ]; then
                    fatal "--install-dir requires a directory argument"
                fi
                INSTALL_DIR="$2"
                shift 2
                ;;
            --install-dir=*)
                INSTALL_DIR="${1#*=}"
                shift
                ;;
            -h|--help)
                usage
                exit 0
                ;;
            *)
                fatal "Unknown argument: $1"
                ;;
        esac
    done
}

usage() {
    cat <<EOF
Usage: install.sh [OPTIONS]

Install the panda CLI binary from the latest GitHub release.

Options:
  --install-dir DIR   Install binary to DIR (default: ~/.local/bin)
  -h, --help          Show this help message
EOF
}


get_latest_version() {
    RELEASES_URL="https://api.github.com/repos/ethpandaops/panda/releases"
    info "Querying latest release from GitHub..."

    response="$(curl -sSfL "$RELEASES_URL" 2>&1)" || \
        fatal "Failed to fetch releases from GitHub. Check your network connection."

    ASSET_SUFFIX="_${OS}_${ARCH}.tar.gz"

    if command -v jq >/dev/null 2>&1; then
        LATEST_TAG="$(printf '%s' "$response" | jq -r \
            '[.[] | select(.draft == false and .prerelease == false)] | .[0].tag_name // empty')"
        VERSION="$(printf '%s' "$response" | jq -r --arg suffix "$ASSET_SUFFIX" \
            '[.[] | select(.draft == false and .prerelease == false) | select(any(.assets[]; .name | endswith($suffix)))] | .[0].tag_name // empty')"
    else
        tags="$(printf '%s' "$response" | grep '"tag_name"' | sed -E 's/.*"tag_name":[[:space:]]*"([^"]+)".*/\1/')"
        LATEST_TAG="$(printf '%s\n' "$tags" | head -n1)"
        VERSION=""
        for tag in $tags; do
            clean="${tag#v}"
            asset="panda_${clean}${ASSET_SUFFIX}"
            url="https://github.com/ethpandaops/panda/releases/download/${tag}/${asset}"
            http_code="$(curl -sSL -o /dev/null -w '%{http_code}' --head "$url" 2>/dev/null)" || true
            if [ "$http_code" = "200" ] || [ "$http_code" = "302" ]; then
                VERSION="$tag"
                break
            fi
        done
    fi

    if [ -z "$VERSION" ] || [ "$VERSION" = "null" ]; then
        fatal "Could not find a release with assets for ${OS}/${ARCH}. The latest release may still be building — try again shortly."
    fi

    if [ -n "$LATEST_TAG" ] && [ "$VERSION" != "$LATEST_TAG" ]; then
        warn "Latest release ${BOLD}${LATEST_TAG}${RESET} is still building. Installing ${BOLD}${VERSION}${RESET} instead."
    else
        info "Latest version: ${BOLD}${VERSION}${RESET}"
    fi
}


download_binary() {
    CLEAN_VERSION="${VERSION#v}"
    ASSET_NAME="panda_${CLEAN_VERSION}_${OS}_${ARCH}.tar.gz"
    DOWNLOAD_URL="https://github.com/ethpandaops/panda/releases/download/${VERSION}/${ASSET_NAME}"

    info "Downloading ${BOLD}${ASSET_NAME}${RESET}..."

    tmpdir="$(mktemp -d)" || fatal "Failed to create temporary directory"
    # shellcheck disable=SC2064
    trap "rm -rf '$tmpdir'" EXIT INT TERM

    tmpfile="${tmpdir}/archive.tar.gz"
    http_code="$(curl -sSfL -w '%{http_code}' -o "$tmpfile" "$DOWNLOAD_URL" 2>/dev/null)" || true

    if [ ! -s "$tmpfile" ]; then
        fatal "Download failed for ${DOWNLOAD_URL} (HTTP ${http_code:-unknown}). Asset may not exist for ${OS}/${ARCH}."
    fi

    verify_checksum

    tar -xzf "$tmpfile" -C "$tmpdir" panda 2>/dev/null || \
        fatal "Failed to extract panda binary from archive"

    tmpfile="${tmpdir}/panda"

    if [ ! -f "$tmpfile" ]; then
        fatal "panda binary not found in archive"
    fi

    info "Download complete"
}


verify_checksum() {
    CHECKSUMS_FILE="${tmpdir}/checksums.txt"
    CHECKSUMS_URL="https://github.com/ethpandaops/panda/releases/download/${VERSION}/checksums.txt"

    curl -sSfL -o "$CHECKSUMS_FILE" "$CHECKSUMS_URL" 2>/dev/null || \
        fatal "Failed to download checksums.txt for ${VERSION}; refusing to install an unverified binary"

    expected="$(grep " ${ASSET_NAME}\$" "$CHECKSUMS_FILE" | awk '{print $1}')"
    if [ -z "$expected" ]; then
        fatal "No checksum entry for ${ASSET_NAME} in checksums.txt"
    fi

    if command -v sha256sum >/dev/null 2>&1; then
        actual="$(sha256sum "$tmpfile" | awk '{print $1}')"
    elif command -v shasum >/dev/null 2>&1; then
        actual="$(shasum -a 256 "$tmpfile" | awk '{print $1}')"
    else
        fatal "Neither sha256sum nor shasum is available; cannot verify the download"
    fi

    if [ "$actual" != "$expected" ]; then
        fatal "Checksum mismatch for ${ASSET_NAME} (expected ${expected}, got ${actual}). Aborting install."
    fi
    info "Checksum verified"

    verify_signature
}

verify_signature() {
    command -v cosign >/dev/null 2>&1 || return 0

    sig="${tmpdir}/checksums.txt.sig"
    pem="${tmpdir}/checksums.txt.pem"
    base="https://github.com/ethpandaops/panda/releases/download/${VERSION}"

    if ! curl -sSfL -o "$sig" "${base}/checksums.txt.sig" 2>/dev/null || \
       ! curl -sSfL -o "$pem" "${base}/checksums.txt.pem" 2>/dev/null; then
        warn "Release ${VERSION} has no Sigstore signature assets; skipping signature verification."
        return 0
    fi

    if cosign verify-blob \
        --certificate "$pem" \
        --signature "$sig" \
        --certificate-identity-regexp 'https://github.com/ethpandaops/panda/.*' \
        --certificate-oidc-issuer https://token.actions.githubusercontent.com \
        "$CHECKSUMS_FILE" >/dev/null 2>&1; then
        info "Sigstore signature verified"
    else
        fatal "Sigstore signature verification FAILED for checksums.txt. Aborting install."
    fi
}

install_binary() {
    if ! mkdir -p "$INSTALL_DIR" 2>/dev/null; then
        fatal "Cannot create install directory: ${INSTALL_DIR}. Check permissions."
    fi

    DEST="${INSTALL_DIR}/panda"

    if ! mv "$tmpfile" "$DEST" 2>/dev/null; then
        if ! cp "$tmpfile" "$DEST" 2>/dev/null; then
            fatal "Cannot write to ${DEST}. Check permissions or use --install-dir."
        fi
        rm -f "$tmpfile"
    fi

    chmod +x "$DEST" || fatal "Failed to make ${DEST} executable"

    info "Installed ${BOLD}panda${RESET} to ${BOLD}${DEST}${RESET}"
}


detect_profile() {
    shell_name="$(basename "${SHELL:-/bin/sh}")"

    case "$shell_name" in
        zsh)
            printf '%s' "${HOME}/.zshrc"
            ;;
        bash)
            if [ -f "${HOME}/.bashrc" ]; then
                printf '%s' "${HOME}/.bashrc"
            else
                printf '%s' "${HOME}/.bash_profile"
            fi
            ;;
        fish)
            printf '%s' "${HOME}/.config/fish/config.fish"
            ;;
        *)
            printf '%s' "${HOME}/.profile"
            ;;
    esac
}

check_path() {
    case ":${PATH}:" in
        *":${INSTALL_DIR}:"*)
            return
            ;;
    esac

    profile="$(detect_profile)"

    shell_name="$(basename "${SHELL:-/bin/sh}")"
    if [ "$shell_name" = "fish" ]; then
        path_line="fish_add_path ${INSTALL_DIR}"
    else
        path_line="export PATH=\"\$PATH:${INSTALL_DIR}\""
    fi

    if [ -f "$profile" ] && grep -qF "$INSTALL_DIR" "$profile" 2>/dev/null; then
        return
    fi

    profile_dir="$(dirname "$profile")"
    mkdir -p "$profile_dir" 2>/dev/null || true

    printf '\n# Added by panda installer\n%s\n' "$path_line" >> "$profile"
    info "Added ${BOLD}${INSTALL_DIR}${RESET} to ${BOLD}${profile}${RESET}"
    PATH_UPDATED=1
}


main() {
    setup_colors
    parse_args "$@"

    PATH_UPDATED=0

    info "Installing ${BOLD}panda${RESET} CLI..."

    detect_os
    detect_arch
    info "Detected platform: ${BOLD}${OS}/${ARCH}${RESET}"

    get_latest_version
    download_binary
    install_binary
    check_path

    printf "\n"
    info "${GREEN}Installation complete!${RESET}"

    case ":${PATH}:" in
        *":${INSTALL_DIR}:"*)
            info "Run ${BOLD}panda init${RESET} to get started."
            ;;
        *)
            if [ "$PATH_UPDATED" = "1" ]; then
                info "Restart your shell, then run ${BOLD}panda init${RESET} to get started."
            else
                info "Run ${BOLD}panda init${RESET} to get started."
            fi
            ;;
    esac
}

main "$@"
