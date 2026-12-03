Name:           mochi-world
Version:        %{_version}
Release:        1%{?dist}
Summary:        Realtime game server for the Mochi ecosystem
# AGPL-3.0-only with the Mochi Application Interface Exception; see
# license.txt and license-exception.md in the source tree.
License:        AGPL-3.0-only
URL:            https://mochi-os.org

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

%files
%attr(755, root, root) /usr/sbin/mochi-world
%config(noreplace) /etc/mochi/world.conf
%dir /var/lib/mochi-world
/usr/lib/systemd/system/mochi-world.service
/usr/share/man/man8/mochi-world.8*

%pre
if ! getent group mochi >/dev/null; then
    groupadd --system mochi
fi
if ! getent passwd mochi >/dev/null; then
    useradd --system --no-create-home --home-dir /var/lib/mochi --shell /usr/sbin/nologin --gid mochi --comment "Mochi server" mochi
fi
# The world-status socket's group: mochi-server chowns <data>/run/world.sock
# to it, so it must exist before that server starts. The world server runs as
# the mochi user, the Mochi server's own, and reaches the socket by ownership.
if ! getent group mochi-world >/dev/null; then
    groupadd --system mochi-world
fi
# The server's own account joins it: the socket is created by mochi-server as
# the mochi user, and Linux only lets you chgrp to a group you are IN, so
# without this the chown fails EPERM and the group is decorative. Groups are
# read at process start, so it takes effect on the next mochi-server restart;
# until then mochi-world reaches the socket by ownership as before.
if getent passwd mochi >/dev/null && ! id -nG mochi 2>/dev/null | tr ' ' '\n' | grep -qx mochi-world; then
    usermod -a -G mochi-world mochi >/dev/null 2>&1 || true
fi

%post
chown -R mochi:mochi /var/lib/mochi-world
# 2.3 ran the server under an account of its own and, with no Mochi server on
# the machine, gave it the bind capability in a drop-in. The unit grants it
# again, so the package's own drop-in goes; one without its first line is the
# operator's and is left.
override=/etc/systemd/system/mochi-world.service.d/acme.conf
if [ -f "$override" ] && [ ! -L "$override" ]; then
    case "$(head -n 1 "$override")" in
        "# Made by the mochi-world package "*)
            rm -f "$override"
            rmdir /etc/systemd/system/mochi-world.service.d 2>/dev/null
            ;;
    esac
fi
systemctl daemon-reload
systemctl enable mochi-world 2>/dev/null || true
# A fresh install ($1 = 1) starts the server and an upgrade ($1 >= 2) restarts
# it. Without the restart an upgraded host keeps serving the old version, whose
# wire protocol and flight model the new client refuses. The restart is here
# because on an upgrade rpm runs this %post, once the new binary is in place,
# and then the OLD package's %postun, which up to 2.2 only reloaded systemd.
# Every package from here on restarts in its own %post, so %postun below only
# reloads: a restart there too would restart the server a second time.
if [ $1 -eq 1 ]; then
    systemctl start mochi-world 2>/dev/null || true
else
    systemctl try-restart mochi-world.service >/dev/null 2>&1 || true
fi

%preun
if [ $1 -eq 0 ]; then
    systemctl stop mochi-world 2>/dev/null || true
    systemctl disable mochi-world 2>/dev/null || true
fi

%postun
systemctl daemon-reload
