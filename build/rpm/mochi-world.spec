Name:           mochi-world
Version:        %{_version}
Release:        1%{?dist}
Summary:        Realtime game server for the Mochi ecosystem
# AGPL-3.0-only with the Mochi Application Interface Exception; see
# license.txt and license-exception.md in the source tree.
License:        AGPL-3.0-only
URL:            https://mochi-os.org
# What the scripts below run, in place before they do.
Requires(pre):  shadow-utils, glibc-common, coreutils, findutils, grep, systemd
Requires(post): systemd, util-linux, coreutils, findutils, glibc-common, sed, gawk, grep
Requires(postun): coreutils, systemd

%description
Mochi is a distributed app platform. This package contains the world server,
a standalone realtime multiplayer game server.

%install
mkdir -p %{buildroot}/usr/sbin
mkdir -p %{buildroot}/etc/mochi
mkdir -p %{buildroot}/var/lib/mochi-world
mkdir -p %{buildroot}/usr/lib/systemd/system
mkdir -p %{buildroot}/usr/share/man/man8
cp %{_sourcedir}/mochi-world %{buildroot}/usr/sbin/
cp %{_sourcedir}/world.conf %{buildroot}/etc/mochi/
cp %{_sourcedir}/mochi-world.service %{buildroot}/usr/lib/systemd/system/
cp %{_sourcedir}/mochi-world.8 %{buildroot}/usr/share/man/man8/

# The state directory is the pre script's to make, where there is none: one in
# the payload is given the payload's owner and mode at every upgrade, whatever
# the operator gave it. A ghost is in no payload, and the package still has it,
# so an upgrade does not remove an empty one and an erase does.
%files
%attr(755, root, root) /usr/sbin/mochi-world
%config(noreplace) /etc/mochi/world.conf
%ghost %dir %verify(not user group mode) /var/lib/mochi-world
/usr/lib/systemd/system/mochi-world.service
/usr/share/man/man8/mochi-world.8*

%pre
# The mochi account is mochi-server's. The world server no longer runs as it,
# but it is still made here, as before, so that a mochi-server installed later
# finds it already in the mochi-world group below: that server never joins the
# group itself.
if ! getent group mochi >/dev/null; then
    groupadd --system mochi
fi
if ! getent passwd mochi >/dev/null; then
    useradd --system --no-create-home --home-dir /var/lib/mochi --shell /usr/sbin/nologin --gid mochi --comment "Mochi server" mochi
fi
# The world server's own group and account. mochi-server gives its world
# socket, /run/mochi/world.sock, and its copies of the certificates it is told
# to share, under /run/mochi/certificates, this group, so a member may push
# world status and serve those; the world server runs as mochi-world, in it, and
# never as mochi, which owns the Mochi server's databases and keys.
if ! getent group mochi-world >/dev/null; then
    groupadd --system mochi-world
fi
if ! getent passwd mochi-world >/dev/null; then
    useradd --system --no-create-home --home-dir /var/lib/mochi-world --shell /usr/sbin/nologin --gid mochi-world --comment "Mochi world server" mochi-world
fi
# The Mochi server's own account joins the group: the socket and the copies
# are made by mochi-server as the mochi user, and Linux only lets you chgrp to
# a group you are IN, so without this the chown fails EPERM, the socket keeps
# the server's own group, which the world server is not in, and no copy is
# made. Groups are read at process start, so a mochi-server already running
# takes the group at its next restart; until then this server cannot push its
# listing or read a copy, which the post script says when it is so.
if getent passwd mochi >/dev/null && ! id -nG mochi 2>/dev/null | tr ' ' '\n' | grep -qx mochi-world; then
    usermod -a -G mochi-world mochi >/dev/null 2>&1 || true
fi
# The server is stopped before its files change hands, and the post script
# starts it again if it ran, or was to be started again. A marker an earlier
# transaction left, which stopped the server and failed before its post script
# ran, is kept: the server it stopped is started by this one's.
case "$(systemctl show mochi-world -p ActiveState --value 2>/dev/null)" in
    active | reloading | activating)
        : > /run/mochi-world.upgrade
        systemctl stop mochi-world >/dev/null 2>&1 || true
        ;;
esac
# The state directory - world.id, the stable listing id, and the ACME cache -
# belongs to the server's own account. Made where there is none, it is handed
# over once, on an upgrade from a package that ran the server as mochi, whose
# directory it is. The directory's own owner alone decides, never a file in it:
# the account the server runs as cannot change that owner, and can put a file
# of mochi's there. One of any other owner is as the operator arranged it, and
# so is a symbolic link, its target the operator's (both tried in the post
# script). Only directories and files with one name are given: a file with
# other names is left, since chown would give every name it has, and a symbolic
# link in it is left as it is, since nothing reads a link's owner. The directory
# goes last, so an interrupted hand-over is done again.
state=/var/lib/mochi-world
if [ ! -e "$state" ] && [ ! -L "$state" ]; then
    mkdir -m 0700 "$state" && chown mochi-world:mochi-world "$state" || true
elif [ ! -L "$state" ] && [ -n "$(find "$state" -maxdepth 0 -user mochi 2>/dev/null)" ]; then
    chmod 0700 "$state" || true
    find "$state" -depth -xdev \( -type d -o -type f -links 1 \) -execdir chown -h mochi-world:mochi-world {} \; || true
fi

%post
systemctl daemon-reload

# What the server reads and writes is tried as the unit runs it, and each path
# it cannot use is named: the mochi account of earlier packages could read what
# this one cannot, and the server would only fail and be restarted. The account,
# its groups, the configuration and the environment are the unit's, with the
# operator's drop-ins. No command that would change such a path is named: the
# account, or another, may have put a link to any file where it is. What to do
# is in mochi-world(8).
show() {
    systemctl show mochi-world -p "$1" --value 2>/dev/null
}
account=$(show User)
account=${account:-mochi-world}
configuration=$(show ExecStart | sed -n 's/.* -\{1,2\}f[ =]\([^ ;]*\).*/\1/p')
configuration=${configuration:-/etc/mochi/world.conf}
environment=$(
    show Environment | tr ' ' '\n'
    for file in $(show EnvironmentFiles | sed 's/ (ignore_errors=[a-z]*)//g'); do
        cat "$file" 2>/dev/null
    done
)

# value FILE SECTION KEY: a configuration file's setting.
value() {
    awk -v section="$2" -v key="$3" '
        /^[ \t]*[#;]/ { next }
        /^[ \t]*\[/ { current = $0; sub(/^[ \t]*\[[ \t]*/, "", current); sub(/[ \t]*\].*/, "", current); next }
        current == section {
            name = $0; sub(/[ \t]*[=:].*/, "", name); sub(/^[ \t]*/, "", name)
            if (name != key) next
            value = $0; sub(/^[^=:]*[=:][ \t]*/, "", value); sub(/[ \t]*[#;].*/, "", value); sub(/[ \t]+$/, "", value)
            gsub(/^["`]|["`]$/, "", value)
        }
        END { print value }' "$1" 2>/dev/null
}

# setting SECTION KEY [DEFAULT]: what the server reads, the environment first.
setting() {
    name=$(echo "MOCHI_$1_$2" | tr a-z A-Z)
    line=$(echo "$environment" | grep "^$name=" | tail -n 1)
    if [ -n "$line" ]; then
        found=$(echo "${line#*=}" | tr -d "\"'")
    else
        found=$(value "$configuration" "$1" "$2")
    fi
    echo "${found:-$3}"
}

# present PATH ...: whether any of them is there.
present() {
    for path in "$@"; do
        if [ -n "$path" ] && { [ -e "$path" ] || [ -L "$path" ]; }; then
            return 0
        fi
    done
    return 1
}

# The unit grants no capability. [acme] answers HTTP-01 challenges on port 80,
# which an unprivileged account binds only with the bind capability, given in a
# drop-in of the package's own where the server answers on port 80 itself,
# [acme] hosts set and no [tls] certificate, and no Mochi server is on the
# machine: its program, its data directory, the directory it shares with this
# server, or the socket [mochi] names. Beside one, a world server that may bind
# ports below 1024 could take its ports while it restarts, obtain a certificate
# for its domain, and collect its users' sign-in cookies; one installed later
# is the server's own to see, and it drops the capability as it starts. The
# package's drop-in is known by its first line, and removed at a later install
# or upgrade where it is no longer wanted. One without that line, or a link, is
# the operator's, and is never changed or removed.
overrides=/etc/systemd/system/mochi-world.service.d
override=$overrides/acme.conf
mark="# Made by the mochi-world package"
# granted: the package's drop-in.
granted() {
    echo "$mark for [acme] on port 80, and removed by it once [acme] is unused or a Mochi server is installed. Delete this line to keep the file as your own."
    echo "[Service]"
    echo "AmbientCapabilities=CAP_NET_BIND_SERVICE"
    echo "CapabilityBoundingSet=CAP_NET_BIND_SERVICE"
}
# ours: whether the drop-in there is the package's.
ours() {
    [ -f "$override" ] && [ ! -L "$override" ] && case "$(head -n 1 "$override")" in "$mark "*) true ;; *) false ;; esac
}
if [ -z "$(setting tls certificate)" ] && [ -n "$(setting acme hosts)" ] && ! present /usr/sbin/mochi-server /var/lib/mochi /run/mochi "$(setting mochi socket)"; then
    if ! present "$override" || { ours && [ "$(cat "$override")" != "$(granted)" ]; }; then
        mkdir -p "$overrides" && granted > "$override"
        systemctl daemon-reload
    fi
elif ours; then
    rm -f "$override"
    rmdir "$overrides" 2>/dev/null
    systemctl daemon-reload
fi

# The groups the unit runs with: Group=, or the account's own, those the account
# is listed in, and SupplementaryGroups=. With another Group= the account's own
# is one of them only where the account is listed in it too.
own=$(id -gn "$account" 2>/dev/null)
group=$(show Group)
group=${group:-$own}
named=$(getent group "$group" | cut -d: -f1)
group=${named:-$group}
groups=$group
for name in $(id -Gn "$account" 2>/dev/null); do
    if [ "$name" != "$own" ] || getent group "$own" | cut -d: -f4 | tr , '\n' | grep -qxF "$account"; then
        groups=$groups,$name
    fi
done
for name in $(show SupplementaryGroups); do
    groups=$groups,$name
done

# as COMMAND ...: runs it as the unit would, from where any account may be.
if command -v setpriv >/dev/null 2>&1; then
    as() {
        (cd / && setpriv --reuid="$account" --regid="$group" --groups="$groups" -- "$@" 2>/dev/null)
    }
else
    as() {
        (cd / && runuser -u "$account" -g "$group" $(echo "-G $groups" | sed 's/,/ -G /g') -- "$@" 2>/dev/null)
    }
fi

# allowed -e|-r|-w|-x PATH: whether the account may.
allowed() {
    as test "$1" "$2"
}

# unreadable DIRECTORY: the entries the account can list there and not read, the
# first few. What an entry is called is whoever made it's to choose.
unreadable() {
    as find "$1/." -maxdepth 1 -type f ! -name world.id ! -exec test -r {} \; -print |
        sed 's|.*/||' | LC_ALL=C tr -c 'A-Za-z0-9._+\n-' '?' | sort | sed '6s/.*/.../; 7,$d' | paste -s -d ' ' -
}

# resolved PATH: where it leads.
resolved() {
    if [ -d "$1" ]; then
        (cd "$1" 2>/dev/null && pwd -P) || echo "$1"
    else
        (cd "$(dirname "$1")" 2>/dev/null && echo "$(pwd -P)/$(basename "$1")") || echo "$1"
    fi
}

# within PATH DIRECTORY: whether it is in the directory.
within() {
    case "$1/" in "$2"/*) return 0 ;; esac
    case "$(resolved "$1")/" in "$(resolved "$2")"/*) return 0 ;; esac
    return 1
}

# mochi-server's data directory, closed to other accounts, and the directory it
# shares with this server, where it makes its world socket and the
# certificates' copies for the mochi-world group as it starts.
core=$(value /etc/mochi/mochi.conf directories data)
core=${core:-/var/lib/mochi}
shared=/run/mochi

# cannot WHAT SETTING: says what the account cannot do, to what is set where.
cannot() {
    echo "mochi-world: the $account user it runs as cannot $1 ($2 in $configuration): see mochi-world(8)" >&2
}

# usable DIRECTORY SETTING: tries a directory the server keeps its state in. It
# makes one that is not there yet, in a directory it may write.
usable() {
    place=$1
    while [ ! -e "$place" ] && [ ! -L "$place" ] && [ "$place" != / ] && [ "$place" != . ]; do
        place=$(dirname "$place")
    done
    refused=
    allowed -x "$place" || refused=enter
    allowed -w "$place" || refused="${refused:+$refused or }write to"
    if [ -n "$refused" ] && [ "$place" = "$1" ]; then
        cannot "$refused $1" "$2"
    elif [ -n "$refused" ]; then
        cannot "make $1" "$2"
    fi
}

if [ -e "$configuration" ] && ! allowed -r "$configuration"; then
    echo "mochi-world: the $account user it runs as cannot read its configuration, $configuration: see mochi-world(8)" >&2
fi
certificate=$(setting tls certificate)
key=
[ -z "$certificate" ] || key=$(setting tls key)
[ "$key" != "$certificate" ] || key=
for path in "$certificate" "$key"; do
    if [ -z "$path" ] || allowed -r "$path"; then
        continue
    elif within "$path" "$shared"; then
        echo "mochi-world: the $account user it runs as cannot read $path yet ([tls] in $configuration): mochi-server copies the certificates its mochi.conf names in [web] share there for the mochi-world group as it starts, once it is in that group, so systemctl restart mochi-server, upgraded first if it is too old to have [web] share" >&2
    else
        cannot "read $path" "[tls]"
    fi
done
data=$(setting world data /var/lib/mochi-world)
usable "$data" "[world] data"
if allowed -e "$data/world.id" && ! allowed -r "$data/world.id"; then
    cannot "read $data/world.id" "[world] data"
fi
if [ -z "$certificate" ] && [ -n "$(setting acme hosts)" ]; then
    cache=$(setting acme cache /var/lib/mochi-world)
    [ "$cache" = "$data" ] || usable "$cache" "[acme] cache"
    entries=$(unreadable "$cache")
    [ -z "$entries" ] || cannot "read $entries in $cache" "[acme] cache"
fi
# The socket the server dials: [mochi] socket, else the shared directory's,
# else, where only that one is there, the one released Mochi servers keep in
# their data directory.
socket=$(setting mochi socket)
if [ -z "$socket" ]; then
    socket=$shared/world.sock
    if [ ! -e "$socket" ] && [ -e /var/lib/mochi/run/world.sock ]; then
        socket=/var/lib/mochi/run/world.sock
    fi
fi
if [ -S "$socket" ] && ! allowed -w "$socket"; then
    if within "$socket" "$core"; then
        echo "mochi-world: the $account user it runs as cannot reach $socket, so a public server is not listed: it is in mochi-server's data directory, which is closed to other accounts, so upgrade mochi-server to a release that keeps it in $shared, or, where one runs outside its service, set [directories] world in its mochi.conf and [mochi] socket in $configuration" >&2
    else
        echo "mochi-world: the $account user it runs as cannot reach $socket, so a public server is not listed: mochi-server takes the mochi-world group as it starts, so systemctl restart mochi-server" >&2
    fi
fi

systemctl enable mochi-world 2>/dev/null || true
# A fresh install ($1 = 1) starts the server. An upgrade ($1 >= 2) starts it
# again where the pre script stopped it, so that the new binary serves: the old
# one speaks a wire protocol and a flight model the new client refuses. It is
# here because on an upgrade rpm runs this script, once the new binary is in
# place, and then the OLD package's postun, which up to 2.2 only reloaded
# systemd. Every package from here on starts it in its own post script, so the
# postun below only reloads: a restart there too would restart it again.
if [ $1 -eq 1 ]; then
    systemctl start mochi-world 2>/dev/null || true
elif [ -e /run/mochi-world.upgrade ]; then
    rm -f /run/mochi-world.upgrade
    systemctl start mochi-world 2>/dev/null || true
fi

%preun
if [ $1 -eq 0 ]; then
    systemctl stop mochi-world 2>/dev/null || true
    systemctl disable mochi-world 2>/dev/null || true
fi

%postun
# An erase removes the bind capability's drop-in where the package made it.
override=/etc/systemd/system/mochi-world.service.d/acme.conf
if [ $1 -eq 0 ] && [ -f "$override" ] && [ ! -L "$override" ]; then
    case "$(head -n 1 "$override")" in
        "# Made by the mochi-world package "*)
            rm -f "$override"
            rmdir /etc/systemd/system/mochi-world.service.d 2>/dev/null
            ;;
    esac
fi
systemctl daemon-reload
