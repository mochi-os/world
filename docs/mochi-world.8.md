% MOCHI-WORLD(8) Mochi | Mochi World Server
% Mochisoft OÜ
% 2026

# NAME

mochi-world - realtime game server for the Mochi ecosystem

# SYNOPSIS

**mochi-world** [**-f** *config_file*]

# DESCRIPTION

**mochi-world** is a standalone realtime multiplayer game server: many
simultaneous sessions, each with many players, over WebTransport (QUIC).
It is crash-only — sessions live in memory and nothing durable is stored —
and open: anyone may run one, players choose which server to play on, and
no Mochi server authentication is involved. Durable concerns (identity,
settings, match history, assets) belong to Mochi apps on Mochi servers.

The server provides:

- A lobby HTTP API (default port 4433/tcp) for listing and creating
  matches, server-wide chat, and server status.
- A WebTransport game transport (default port 4433/udp) carrying inputs,
  snapshots, and events at a fixed tick rate.

It runs as the dedicated **mochi** user when installed from the deb/rpm
package, logs to standard output (captured by the journal under systemd),
and keeps its state - the stable listing id and the optional ACME certificate
cache - in */var/lib/mochi-world*.

# OPTIONS

**-f** *config_file*
:   Path to *world.conf*. Defaults to */etc/mochi/world.conf*, or
    *%ProgramData%\\Mochi\\world.conf* on Windows. A missing configuration
    file is not an error; every setting has a default. On Windows the
    installer does not install *world.conf*: it ships *world.conf.default*
    beside it, and when *world.conf* is missing at that default path the
    server creates it from *world.conf.default* before reading it. An upgrade
    may replace *world.conf.default* and never touches *world.conf*, however
    it was edited, copied in or restored. *world.conf* is written whole as
    *world.conf.new* and then renamed into place, never over a file already
    there; a *world.conf.new* left by an interrupted start is removed at the
    next. Any local account may create either file while it is missing, so at
    each start the server refuses to start if *world.conf*, or
    *world.conf.default* when it is about to copy it, is a link or a
    junction, is not a regular file, has other names (hard links), is owned
    by an account other than SYSTEM, TrustedInstaller, Administrators, the
    account it runs as, the owner that account gives what it creates, and the
    account the installed **mochi-world** service is configured to run as, or
    lets any other account write to it, delete it, or change its permissions
    or owner. An administrator's own account is another account: a file it
    owns is refused. It also refuses if a directory on the way to the file
    from the drive's root is a reparse point, such as a link, a junction or a
    folder another volume is mounted in, is owned by any other account, or
    lets any other account
    delete or rename it, delete or rename what it holds, or change its
    permissions or owner; on a drive **subst** made, or a letter mapped to a
    folder on a share, the way is judged from the root of the drive or share
    it leads to. Each refusal names the file or directory, the account and
    what it may do: remove the file, take that right away, or make
    Administrators its owner, with `icacls "path" /setowner *S-1-5-32-544`.
    The default path is
    recognised however **-f** spells it, an 8.3 name, a link on the way or a
    **subst** drive included, whether *world.conf* is there yet or not; a
    configuration named with **-f** elsewhere is never created or checked.

# CONFIGURATION

*world.conf* is an INI file. Every key can also be set by environment
variable as **MOCHI\_<SECTION>\_<KEY>** (for example
**MOCHI_WORLD_NAME**), which takes precedence over the file.

## [log]

**debug**
:   Enable debug logging. Default *false*.

## [world]

**name**
:   The server name shown to players in the lobby. Default *Mochi world*.

**standing**
:   Comma-separated list of permanent sessions to create at startup. Replaces
    the default of one standing session per registered game rather than adding
    to it, so a list naming one game leaves every other game without one.

**public**
:   *true* to publish this server in the network-wide join list. Requires a
    Mochi server on the same machine: the server pushes its status - name,
    address, flight version, per-service player counts - over the Mochi
    server's local world socket, on change (at most once a minute) and on a
    ten-minute idle floor. Listings expire 45 minutes after the last push.
    With *public* false or unset, nothing is pushed and no Mochi server is
    needed; players join by URL. Requires **name**: a public server with no
    name refuses to publish and logs a warning. Default *false*.

**data**
:   Directory for the server's persistent state, currently the stable
    listing id (*world.id*) - what makes a rename update the existing
    listing rather than create a second one. Default */var/lib/mochi-world*,
    or *%ProgramData%\\Mochi\\world* on Windows (the [acme] cache shares that
    default via its own key). On Windows, at each start, however it is run,
    the server restricts this directory, and the [acme] cache when [acme]
    hosts is set, to SYSTEM, Administrators, the account the installed
    **mochi-world** service is configured to run as, and the account it runs
    as unless that is SYSTEM or holds Administrators enabled, as an elevated
    administrator's does, leaving an owner no rights beyond reading the
    access list. Before it
    does, it walks to each directory from the drive's root, creating a
    missing directory one level at a time, and refuses to start if the
    directory, or one on the way to it, is a link or a junction (set this
    key, or [acme] cache, to the directory it leads to instead), a folder
    another volume is mounted in (give that volume a drive letter and set the
    key to a directory on it), or another reparse point (remove it with
    `fsutil reparsepoint delete "path"`), has a name ending in a dot or a
    space, is owned by an account other than SYSTEM, TrustedInstaller,
    Administrators, those two and the owner the account it runs as gives what
    it creates, or lets any other account delete or rename it, delete or
    rename what it holds, or change its permissions or owner; a directory it
    creates is refused when what it inherits allows that, and a drive's root
    is refused as either directory. On either directory itself, when its
    permissions are protected from inheriting, as a restriction or an
    administrator left them, entries letting another account delete it or
    change its permissions or owner are not refused, since restricting
    replaces them; once it is restricted the server walks to it again, and
    refuses to start unless the path still leads to the directory it
    restricted. A directory that already carries the
    restriction is checked at its top level only: the server refuses to
    start if it holds there a link, a file with other names (hard links) or
    an entry owned by any other account. Any other directory is restricted
    first, marked as unfinished, and then checked: its top level as above,
    and the whole tree below it, refusing a link, a junction or another
    reparse point, a file with other names, an entry owned by any other
    account, one granting any other account permissions of its own rather
    than inherited, since restricting replaces only inherited permissions,
    and a file whose permissions, inherited ones included, let any other
    account write to it, delete it, or change its permissions or owner, as a
    file moved in from elsewhere keeps (copy it in again, or reset them with
    `icacls "path" /reset`). A refusal leaves the directory restricted and
    marked, so no other account can add anything while it is put right, and
    the next start does the work again. When the directory's permissions
    still inherited from the directory above, as on the first start after an
    installation or an upgrade from a release that did not restrict it, or
    when the last start left the work unfinished, the server then makes
    everything in the directory new: each file is copied to a new file and
    the old one deleted, and each directory made again, so that a file
    another account opened before cannot be read for what the server writes
    later. A copy does not keep the read-only attribute. An empty directory
    that became a link or a junction meanwhile is made again as a directory;
    any other reparse point found then is refused: replace it with a copy of
    itself, which holds its data without one. Permissions an administrator
    set, protected from inheriting, are replaced by the restriction without
    making anything new. If another process holds an entry open, has it
    locked or mapped, or is deleting it, the server does not start, and names
    it: restart the computer, then start the server. Only once all of that
    is done is the directory's mark taken off. The server keeps an empty
    file, *.keep*, in each directory, and never removes it. Each refusal
    names the directory or entry, the account and what it may do. A
    directory on a volume that keeps no access lists, such as FAT, is checked
    only for reparse points and is left as it is, with a warning.
    With this key unset and no *world.id* in the new directory, the server
    copies in the *world.id* an earlier release kept in
    *\\var\\lib\\mochi-world* on the same drive, if it is a regular file
    holding a valid listing id, no directory on the way to it is a link or a
    junction, and neither it nor any of them is owned by an account other
    than those; a refusal is logged. The old directory is left unchanged.
    Nothing else is carried over: the ACME account and the certificates are
    obtained again. The Windows service also keeps its log, *mochi-world.log*,
    in this directory.

## [*service*]

One optional section per hosted game (e.g. *[air]*), overriding the
server-wide listing values for that service:

**name**
:   Display name for this service in its game's join list. Defaults to the
    *[world]* name.

**public**
:   *false* to keep this service out of the join list while others publish.
    Defaults to the *[world]* value.

A service may appear once: for two separately-branded instances of one game,
run a second **mochi-world** with its own configuration, port, and data
directory - each gets its own listing.

## [mochi]

**socket**
:   Path of the co-located Mochi server's world socket (named pipe on
    Windows). Default */var/lib/mochi/run/world.sock*, matching a standard
    native install; point it elsewhere for a relocated data directory. The
    socket's group permission (**mochi-world**, plus the **mochi** user and
    root) is the entire credential - there is no token and no TLS on a
    same-machine channel the operating system already gates.

    This package creates the **mochi-world** group and adds the **mochi**
    account to it. The shipped unit runs this server as **mochi**, which
    reaches the socket as its owner; the group exists so the server can
    instead be run under an account of its own - put that account in
    **mochi-world** and give it the data directory below. That is the
    stricter arrangement, since this server accepts connections from anyone
    on the internet while the **mochi** account owns the Mochi server's
    databases and keys.

## [lobby]

**listen**
:   Lobby bind address. Default all interfaces.

**port**
:   Lobby TCP port. Default *4433*.

**address**
:   The lobby's public URL, which a public server publishes to the
    network-wide join list. Defaults to [transport] address while both ports
    are the same; must be set when they differ, including behind a proxy that
    forwards the transport's port number to a different lobby port. Without it
    such a server is not listed, and says so at start.

## [transport]

**listen**
:   Game transport bind address. Default all interfaces.

**port**
:   Game transport UDP port. Default *4433*.

**address**
:   The public URL advertised to clients, for example
    *https://example.com:4433*. Also used as the subject of the ephemeral
    certificate when no operator certificate is configured. When unset, each
    client is told the host it reached the lobby at, on this port.

## [tls]

**certificate**, **key**
:   Paths to an operator-provided certificate chain and private key, serving
    both the lobby and the transport. The pair is reloaded automatically
    when the certificate file changes on disk, so an external renewal
    applies without a restart. Both keys may point at the same file if it
    contains the certificate chain and the key together. On Windows the
    server refuses to start, and a reload keeps the pair it serves, if
    either file, or a directory on the way to it, is one it would refuse as
    *world.conf* (see **-f**), or if any other account may read the key, or
    the one file holding both; a key on a volume that keeps no access lists
    is refused too. The refusal names the account. A refused reload is
    warned of once, and the files are checked again only when either
    changes; while the old pair is served it is warned of again when it is
    due for renewal, in the last third of its validity, and when it expires.
    Copy both into the [world] data directory, which only the server and
    Administrators may read or change, and delete the originals: a file
    moved there keeps the permissions it had, so after a move reset them
    with `icacls "path" /reset`.

## [acme]

**hosts**
:   Comma-separated hostnames to obtain Let's Encrypt certificates for.
    Enables the built-in ACME client: certificates are obtained and renewed
    automatically. Validation uses HTTP-01, so port 80 must be reachable
    from the internet. Ignored when [tls] certificate is set.

**cache**
:   Directory for obtained certificates. Default */var/lib/mochi-world*, or
    *%ProgramData%\\Mochi\\world* on Windows. Used, and on Windows checked
    and restricted as [world] data is, only when **hosts** is set.

When neither [tls] nor [acme] is configured, an ephemeral self-signed
certificate is generated and rotated every few days; game clients pin its
hash, which the lobby advertises.

## [limits]

**idle**
:   Seconds before an idle session is removed. Default *300*.

**sessions**
:   Maximum concurrent sessions. Default *100*.

**players**
:   Maximum players in one session, and the default capacity when a match is
    created without one. Default *100*, maximum *128* - the snapshot names an
    aircraft's slot in seven bits, so a higher setting is clamped and warned
    about. This is per session, not server-wide: the only global ceiling is the
    fixed 512 concurrent connections each public listener accepts, which is not
    configurable. A session whose capacity fills the 128 slots has no room for
    practice bots, which are seated above the players.

**creates**
:   Session creations allowed per client address per minute. Default *10*.

**chats**
:   Lobby chat messages allowed per client address per minute. Default *20*.

**withdraws**
:   Offer withdrawals allowed per client address per minute. Default *30*.

**browses**
:   Status, match-list, chat and map reads allowed per client address per
    minute. Default *25* for each of **hosts**, *400* at its default, and at
    least *50*: a player spends about 20 a minute, on the server page or in a
    match, so this admits as many players behind one address as **hosts**
    does, with room for the map each fetches to join; the floor covers one
    player on an older client, which spends 44.

**offers**
:   Matches one client address may hold open with nobody connected to them:
    offers nobody has joined yet, and matches everyone has left. Default *3*.

**hosts**
:   Game connections one client address may hold at once. Default *16*.
    Raise it for a LAN event or a campus behind one address; the **browses**
    default rises with it, as do the lobby connections that address may hold
    at once, four for each, until *32* hosts: there the share stops at *128*
    connections per address, a quarter of the lobby's *512* in all. A value
    under *1* is warned about once and read as the default.

**plays**
:   Game connections one client address may open per minute. Default *30*.

Every per-address budget counts an IPv6 client against its /64 prefix rather
than its literal address, since a single subscriber is normally given a whole
/64.

# FILES

*/etc/mochi/world.conf*
:   Server configuration.

*%ProgramData%\\Mochi\\world.conf*, *%ProgramData%\\Mochi\\world.conf.default*
:   Server configuration on Windows, and the default the installer ships,
    from which the server creates *world.conf* when it is missing. The server
    refuses either when another account may have planted it (see **-f**). An
    uninstall removes the default and leaves *world.conf*.

*%ProgramData%\\Mochi\\world\\mochi-world.log*
:   Log of the Windows service, in the [world] data directory. It is opened
    once that directory has been checked and restricted, and what the server
    logged before then is written to it first. A failure that stops the
    service before then also goes to the Windows Application event log,
    source *mochi-world*; so does what was logged before, when the file
    cannot be opened.

*/var/lib/mochi-world*
:   Persistent state: ACME certificate cache and the stable listing id
    (*world.id*). Purging the package, or the macOS uninstaller, removes it;
    the server is then listed as a new one.

*/usr/lib/systemd/system/mochi-world.service*
:   systemd unit shipped by the deb/rpm packages. Override it with a drop-in
    under */etc/systemd/system/mochi-world.service.d/*, which an upgrade
    leaves alone.

# SEE ALSO

**mochi-server**(8)
