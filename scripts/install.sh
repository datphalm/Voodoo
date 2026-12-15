#!/bin/sh
# Keep the entry point last so a partial download cannot start the install.
install_voodoo() (
    set -eu
    umask 077
    unset TAR_OPTIONS
    die() { printf 'voodoo: %s\n' "$*" >&2; exit 1; }
    help='install.sh [--version vX.Y.Z] [--bin-dir /path] [--from /local/dist] [--dry-run] [--uninstall]'
    version=latest
    bin=$HOME/.local/bin
    from=
    dry=no
    uninstall=no
    while [ "$#" -gt 0 ]; do
        case $1 in
            --version|--bin-dir|--from)
                [ -n "${2:-}" ] || die "missing value for $1"
                case $1 in
                    --version) version=$2 ;;
                    --bin-dir) bin=$2 ;;
                    --from) from=$2 ;;
                esac
                shift ;;
            --dry-run) dry=yes ;;
            --uninstall) uninstall=yes ;;
            --help|-h) echo "$help"; exit 0 ;;
            *) die "$help" ;;
        esac
        shift
    done

    case $bin in /*) ;; *) die "use an absolute --bin-dir" ;; esac
    case $from in ''|/*) ;; *) die "use an absolute --from directory" ;; esac
    base=https://github.com/datphalm/Voodoo/releases
    if [ "$version" = latest ]; then
        base=$base/latest/download
    else
        version=${version#v}
        case $version in *[!0-9.]*) die "invalid version" ;; esac
        printf '%s\n' "$version" | grep -Eq '^(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}$' || die "expected vX.Y.Z"
        base=$base/download/v$version
    fi
    if [ "$uninstall" = yes ]; then
        printf 'Uninstall voodoo from %s\n' "$bin"
        [ -d "$bin" ] || exit 0
    else
        platform=$(uname -s)/$(uname -m)
        case $platform in
            Linux/x86_64|Linux/amd64) target=linux-amd64 ;;
            Darwin/arm64|Darwin/aarch64) target=darwin-arm64 ;;
            Darwin/x86_64) target=darwin-amd64 ;;
            *) die "no prebuilt archive for $platform" ;;
        esac
        archive=voodoo-$target.tar.gz
        printf 'Install %s/%s to %s\n' "${from:-$base}" "$archive" "$bin"
    fi
    [ "$dry" = no ] || exit 0

    digest() {
        if command -v sha256sum >/dev/null; then
            line=$(sha256sum < "$1") || die "cannot hash $1"
        else
            line=$(shasum -a 256 < "$1") || die "cannot hash $1"
        fi
        printf '%s' "${line%% *}"
    }
    fetch() {
        if [ -n "$from" ]; then
            cp "$from/$1" "$stage/$1"
        else
            curl -q -fsSL --proto '=https' --proto-redir '=https' --retry 2 \
                --connect-timeout 10 --max-time 120 -o "$stage/$1" "$base/$1" ||
                die "check connectivity and choose a release with archives and SHA256SUMS"
        fi
    }
    verify() {
        expected=$(awk -v name="$1" '{ sub(/\r$/, "") }
            $2 == name || $2 == ("*" name) { n++; hash=$1; if (NF != 2) exit 1 }
            END { if (n != 1 || length(hash) != 64 || hash ~ /[^a-f0-9]/) exit 1; print hash }' \
            "$stage/SHA256SUMS") || die "missing or ambiguous checksum for $1"
        actual=$(digest "$2")
        [ "$actual" = "$expected" ] || die "SHA256 mismatch for $1"
    }

    # Walk one component at a time before creating a missing child. Keep
    # staging, publication and rollback relative to the directory we enter.
    case "$bin/" in */../*) die "refusing parent traversal in --bin-dir" ;; esac
    path=$bin
    # The host filesystem determines the system aliases, even when a
    # PATH wrapper selects an archive for a different platform.
    if [ "$(command -p uname -s)" = Darwin ]; then
        case "$path" in
            /var|/var/*|/tmp|/tmp/*|/etc|/etc/*) path=/private$path ;;
        esac
    fi
    cd -P /
    rest=${path#/}
    while [ -n "$rest" ]; do
        part=${rest%%/*}
        case "$rest" in */*) rest=${rest#*/} ;; *) rest= ;; esac
        case "$part" in ''|.) continue ;; esac
        [ ! -L "./$part" ] || die "refusing a symlink in bin directory $bin"
        if [ ! -d "./$part" ]; then
            [ "$uninstall" = no ] || die "bin directory changed"
            mkdir "./$part"
        fi
        cd -P "./$part"
    done
    legacy='voodoo voodoo-driver-android voodoo-driver-audio voodoo-driver-fsclip voodoo-driver-sysmon'
    extra='voodoo-driver-native voodoo-driver-gfx voodoo-driver-vm voodoo-driver-net'
    tools="$legacy $extra"
    receipt=.voodoo-install.sha256
    stage=.voodoo-install.lock
    mkdir "$stage" || die "cannot lock $bin/$stage (another install or interrupted update?)"
    done_ok=no
    cleanup() {
        trap '' HUP INT TERM
        if [ "$done_ok" = no ]; then
            # A signal can arrive after mv or ln succeeds, before the shell
            # executes another statement. Inspect what actually moved.
            keep=no
            for f in $tools "$receipt"; do
                if [ ! -L "./$f" ] && [ "$stage/new/$f" -ef "./$f" ]; then
                    rm -f "./$f" || keep=yes
                fi
                if [ -e "$stage/old/$f" ] || [ -L "$stage/old/$f" ]; then
                    if [ -e "./$f" ] || [ -L "./$f" ]; then
                        keep=yes
                    else
                        mv "$stage/old/$f" "./$f" || keep=yes
                    fi
                fi
            done
            if [ "$keep" = yes ]; then
                printf 'Could not restore every file. Kept backups in %s/%s/old\n' "$bin" "$stage" >&2
                exit 1
            fi
        fi
        rm -rf "$stage"
    }
    trap cleanup 0
    trap 'exit 1' HUP INT TERM
    mkdir "$stage/old" "$stage/new"
    # Only move names from one of the two complete, recognized receipts.
    # The byte-for-byte comparison after moving still validates every hash.
    [ ! -L "$receipt" ] || die "refusing symlink $bin/$receipt"
    installed=
    if [ -f "$receipt" ]; then
        names=$(awk '{print $2}' "$receipt") || die 'cannot read installation receipt'
        if [ "$names" = "$(printf '%s\n' $legacy)" ]; then
            installed=$legacy
            if [ "$uninstall" = yes ]; then
                tools=$legacy
            else
                for f in $extra; do
                    [ ! -e "$f" ] && [ ! -L "$f" ] || die "refusing unmanaged file $bin/$f"
                done
            fi
        elif [ "$names" = "$(printf '%s\n' $tools)" ]; then
            installed=$tools
        else
            die 'invalid installation receipt'
        fi
    fi
    for f in $tools "$receipt"; do
        [ ! -L "$f" ] || die "refusing symlink $bin/$f"
        if [ -e "$f" ] && { [ ! -f "$f" ] || [ ! -f "$receipt" ]; }; then
            die "refusing unmanaged file $bin/$f"
        fi
    done
    if [ -z "$installed" ] && [ "$uninstall" = yes ]; then exit 0; fi

    if [ "$uninstall" = no ]; then
        fetch SHA256SUMS
        fetch "$archive"
        verify "$archive" "$stage/$archive"
        # Never let tar choose an output path. Check the nine payloads against
        # the individual binary hashes as well as the enclosing archive hash.
        for f in $tools; do
            tar -xOzf "$stage/$archive" "$f" > "$stage/new/$f"
            verify "$f-$target" "$stage/new/$f"
            chmod 755 "$stage/new/$f"
            printf '%s  %s\n' "$actual" "$f" >> "$stage/new/$receipt"
        done
    fi
    if [ -n "$installed" ]; then
        for f in $installed "$receipt"; do
            [ -f "$f" ] && [ ! -L "$f" ] || die "installed file changed or missing at $bin/$f"
            mv "./$f" "$stage/old/$f"
        done
        for f in $installed; do
            hash=$(digest "$stage/old/$f")
            printf '%s  %s\n' "$hash" "$f"
        done > "$stage/current"
        cmp -s "$stage/current" "$stage/old/$receipt" || die "installed files changed, restoring them"
    fi
    if [ "$uninstall" = no ]; then
        for f in $tools "$receipt"; do
            # A same-filesystem hard link cannot overwrite a file created during download.
            [ ! -e "./$f" ] && [ ! -L "./$f" ] || die "destination changed at $bin/$f"
            ln "$stage/new/$f" "./$f"
        done
    fi
    done_ok=yes
    if [ "$uninstall" = no ]; then
        case :$PATH: in
            *:"$bin":*) ;;
            *) if [ "$bin" = "$HOME/.local/bin" ]; then
                   echo 'Add this line to your shell profile and run it now'
                   echo 'export PATH="$HOME/.local/bin:$PATH"'
               else
                   printf 'Add %s to PATH to run voodoo.\n' "$bin"
               fi ;;
        esac
    fi
)
install_voodoo "$@"
