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

Installed from the deb, rpm or macOS package it runs under an account of its
own, **mochi-world** (**\_mochi-world** on macOS). It never runs as the Mochi
server's **mochi** account, which owns that server's databases and keys: this
server takes connections from anyone on the internet. It logs to standard
output (captured by the journal under systemd), and keeps its state - the
stable listing id and the optional ACME certificate cache - in
*/var/lib/mochi-world*, which its account owns.

An upgrade from a package that ran the server as **mochi** hands the state
directory to **mochi-world** once, when **mochi** owns the directory itself.
The deb and rpm packages give it what the directory holds, leaving a file
with other names (hard links) as it is. The macOS package copies what it
holds into a new directory, read as the old account and written as the new,
and removes the old one, or puts the old one back when it cannot and says so.
The packages then test, as the account the server runs as, the
configuration, the **[tls]** files, the state directories and the Mochi
server's socket, and name any it cannot reach (see **ACCESS**). To run the
server under another account, set *User=* and *Group=* in a drop-in (see
**FILES**), point **[world]** *data* and **[acme]** *cache* at a directory
that account owns, add it to *ReadWritePaths=* in the same drop-in, and put
the account in the **mochi-world** group if it is to be listed or to use the
Mochi server's certificate.

# ACCESS

After an install or upgrade the deb, rpm and macOS packages try each path
the server is configured to use as the server would: as its account, with
*Group=* (or the account's own group), every group that lists the account,
and *SupplementaryGroups=*. Each path it cannot use is named, with the
setting that names it, as "the mochi-world user it runs as cannot read
*path* ([tls] in /etc/mochi/world.conf)". The server fails and is restarted
until each is put right.

No command is printed. The account may write its own directories, and may
have left a link there to any file on the machine: chown, chmod or chgrp run
as root on such a path, or on anything below it, act on that file. Put each
right as below, which never changes the owner or permissions of a path the
account may write. On macOS the accounts are **\_mochi-world** and
**\_mochi**.

**cannot read its configuration**
:   */etc/mochi/world.conf* is root's, in a directory only root may write, so
    where it is a file and not a link it may be given to the group:
    `chgrp mochi-world /etc/mochi/world.conf` and
    `chmod 0640 /etc/mochi/world.conf`. A configuration named by **-f** in a
    directory the account may write is copied out of it first.

**cannot read** *path* **([tls] ...)**
:   A Mochi server's own certificate is never read where it keeps it: keep
    a name for this server in its **[web]** *share* and point both keys at
    the copy it makes (see **[tls]**). For any other pair, of a name of this
    server's own and not one a site signs users in at, copy it, as root,
    from a file in a directory the account cannot write into a new file in
    another:

        install -m 0640 -o root -g mochi-world /etc/ssl/private/world.example.org.pem /etc/mochi/world.example.org.pem

    point both keys at the copy, and copy again from whatever renews the pair
    (certbot's `--deploy-hook`, for one). "Cannot read *path* yet" names a
    copy in */run/mochi* (*/var/lib/mochi-run* on macOS), which the Mochi
    server makes as it starts, for each domain its **[web]** *share* names,
    once its account is in the **mochi-world** group: restart it, upgraded
    first if it is too old to have **[web]** *share*.

**cannot enter**, **cannot write to** or **cannot make** *directory* **([world] data ...)** or **([acme] cache ...)**
:   Give the server a new directory, in one only root may write, and point
    the setting at it, leaving the old one as it is:

        install -d -m 0700 -o mochi-world -g mochi-world /srv/mochi-world

    To keep the listing id, carry *world.id* over, read as the account that
    owns the old directory and written as the server's:

        sudo -u mochi cat /srv/old/world.id | sudo -u mochi-world tee /srv/mochi-world/world.id >/dev/null

    An [acme] cache need not be carried: the server obtains its certificates
    again. A directory in the Mochi server's data directory is that server's;
    the server's own goes elsewhere.

**cannot read** *data*/world.id
:   An upgrade leaves a file with other names (hard links) to its old owner.
    Remove it as the server's account, `sudo -u mochi-world rm
    /var/lib/mochi-world/world.id`, and the server makes a new one; it is
    then listed as a new server.

**cannot read** *entries* **in** *cache* **([acme] cache ...)**
:   Another account wrote them: point **[acme]** *cache* at a new directory,
    as above. Names another account chose are printed with **?** for any
    character but letters, digits, `.`, `_`, `+` and `-`, and only the
    first five.

*state* **could not be copied for the \_mochi-world user**
:   The macOS package copies the state directory as the two accounts, and a
    file **\_mochi** cannot read, or a full disk, stops it; the directory is
    left as it was. Free the disk, or give up the old state by moving it
    aside, `sudo mv /var/lib/mochi-world /var/lib/mochi-world.old`, and
    install the package again: it makes a new directory, and the server is
    listed as a new one.

**an earlier hand-over of** *state* **stopped part way and could not be put back**
:   The old directory is in */var/lib/mochi-world.handover/state*. Move the
    partial one aside and the old one back, `sudo mv /var/lib/mochi-world
    /var/lib/mochi-world.partial` and `sudo mv
    /var/lib/mochi-world.handover/state /var/lib/mochi-world`, and install
    the package again. What is left in */var/lib/mochi-world.handover* may
    then be removed with `sudo rm -rf`, which follows no link.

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
    what it may do, and how to put it right: for a directory on the way,
    take that right away; for *world.conf* or *world.conf.default* itself,
    refused for its permissions or for other names, the server moves it
    itself into a holding directory beside it that no other account can
    change, as below, and copies what it holds there, as
    *world.conf-checked*, a new file with that directory's permissions:
    check that copy, then from an elevated cmd prompt copy it to the
    file's path with the `copy` the refusal names, which deletes and
    renames nothing there. The file moved keeps its own permissions and
    any handle another account opened to write to it, so it is never what
    is copied back; putting its permissions right would keep the same
    file; and the account that may delete it may also put a junction at
    its name, which a `del` would empty. When what was moved is not a
    regular file, as a junction put at its name before the move, no copy
    is named: write the file anew from an elevated cmd prompt; or, for what another account
    owns, replace it with a new one, never giving it another owner, which
    would keep the object, and any handle its maker opened while it could.
    The owner is judged before other names: a hard link has the owner of
    the file it names, so another account's link to the operator's
    *world.conf* is refused where it is, never moved. Where the directory
    holding a file another account owns lets
    another account make files in it, so that account could have planted
    it, the server moves the file itself, as itself, into a holding
    directory beside it (see **[world]** *data*), where its maker can no
    longer change it, and refuses that start, at once, before any default
    is used; to keep it, check what it holds, then copy it from an
    elevated command prompt with the `copy` the refusal names:
    *world.conf* back to its path, and a **[tls]** file into the
    **[world]** *data* directory, under a name free there, pointing the
    setting that named it at the copy. Where no other account can make
    files there, or change the directory's permissions or owner to let
    itself, read in order, so that an entry denying it that right ahead of
    one granting it counts, the file may be that account's own, named by
    mistake: it is refused, naming its owner, with no command, and left as
    it is. Never copy a file of your own over it, which keeps that
    account's file object, its owner, permissions and open handles, and
    empties its file: put a **[tls]** file of your own in the **[world]**
    *data* directory, or another only SYSTEM, Administrators and the
    server's accounts can read, and point the setting at it. *world.conf*
    stays at the installer's path, the only one it is judged at, which
    every upgrade or repair names to the service again: rename it aside
    and write a new one there from an elevated command prompt, with the
    `ren` and `copy` the refusal names, then check what the copy holds
    before the next start judges it. For *world.conf.default*, write
    *world.conf* beside it yourself. A
    **[tls]** file judged again while the server runs, after it changes, is
    never moved: the pair loaded before is kept, and the refusal is warned
    of. A directory on the way is renamed
    aside and made again from an elevated command prompt,
    `ren "path" "name-replaced-..."`, then `mkdir "path"`; move back into
    it, as it is, any state directory of the server's it held, which keeps
    its permissions, and copy back only files you recognise, never a
    directory. `ren` never replaces what is at its new name. The default
    path is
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
    access list. When it runs elevated under a policy that makes an
    administrator's own account the owner of what it creates, it makes
    Administrators that owner instead, at start-up. Before it restricts a
    directory, it walks to it from the drive's root, creating a missing
    directory on the way one level at a time, and refuses to start if a
    directory on the way is a link or a junction (set this key, or [acme]
    cache, to the directory it leads to instead), a folder another volume
    is mounted in (give that volume a drive letter and set the key to a
    directory on it), or another reparse point (set the key to a path that
    does not pass through it), has a name ending in a dot or a space, is
    owned by an account other than SYSTEM, TrustedInstaller, Administrators
    and those two, or lets any other account delete or rename it, delete or
    rename what it holds, or change its permissions or owner. A drive's root
    is refused as either directory, and so, before anything changes, is:
    the Windows directory or one in it; %ProgramData% and
    *%ProgramData%\\Mochi*; either Program Files or anything in it; the
    directory holding the server's program, or one holding that; the folder
    holding the accounts' profiles, an account's folder in it, and Public;
    and a directory that is, is in or holds mochi-server's data or cache
    directory (*%ProgramData%\\Mochi\\data* and *cache*, and where its
    installer put them). A link or junction on the way to one of these is
    followed only when it and the directory holding it are owned by
    SYSTEM, TrustedInstaller, Administrators, the account the server runs
    as or the account its service runs as, and neither lets any other
    account write to it, change it, delete it or replace it; the walk then
    starts over from the path it names, a drive's, a mounted volume's or
    one relative to the link, judging each link on the way there the same
    way, up to eight. A reparse point that names no other place is walked
    through. Otherwise, and for a link to a share, that path is compared as
    spelled. The directory itself is refused if it is a link, a junction or
    a mount point (remove it with `rmdir "path"`, which leaves what it
    leads to as it is), another reparse point (remove it with
    `fsutil reparsepoint delete "path"`, and when its permissions are
    protected from inheriting, restart the computer before starting the
    server), or owned by any other account. Such a directory may be that
    account's own, named by mistake, so the server moves it out, as below,
    so that the next start makes a new one, restricted, never given
    another owner, only when it holds nothing but names the server writes
    there, or it is the server's own default directory,
    *%ProgramData%\\Mochi\\world*; a directory **[world]** *data* or
    **[acme]** *cache* must not be (see below) is refused as that first.
    Any other is refused, naming its owner, with no command, and left as
    it is: set the setting to a directory of its own, or remove that one.
    When its permissions are protected from inheriting, as a restriction or
    an administrator left them, entries letting other accounts delete it,
    change its permissions or take ownership of it are refused too, naming
    each account and the `icacls "path" /remove:g *SID /l` command that
    removes what it is given, since such an account could keep those rights
    through a handle it opened before. A directory a start that is neither
    the service nor elevated cannot open is refused without removing it:
    it is most likely restricted for the service; run the server as its
    service, or elevated. One that a start running as SYSTEM or elevated
    cannot open, though every restriction lets them in, was made by another
    account or changed by its owner. What it holds cannot be read, so the
    server moves it out, as below, only when it is the default directory,
    and the next start makes a new one; elsewhere it is refused with no
    command and left as it is. Once it is
    restricted the server walks to it again, and refuses to start unless
    the path still leads to the directory it restricted. A start is refused
    while another start of the server is readying a directory in the same
    directory, so state directories that share one are readied one start
    at a time, or while the directory is the current directory of a
    command prompt or another program. Starts are told apart through an
    object in a namespace only SYSTEM and Administrators can open; one
    another process made is used only when SYSTEM or Administrators own
    it. A start whose account is neither claims nothing, so two such starts
    are not kept apart, and one that is but cannot make or use it is
    refused: restart the computer.

    A directory that already carries the restriction is judged at every
    start, its whole tree: the server refuses to start if it holds a link,
    a file with other names (hard links: delete it in Explorer or at a cmd
    prompt, never in PowerShell, which runs what a name holds inside
    double quotes, unless it is a file the server made, such as *world.id*
    or an ACME key, which you replace with a copy made in the same
    directory from an elevated cmd prompt,
    which has one name and the directory's permissions; another account
    that may read a file can give it a name of its own where the system
    lets it), an entry owned by any other account, or one giving another
    account permissions of its own, such as
    Explorer's "Continue to permanently get access" leaves for an
    administrator's account (remove what it gives them with
    `icacls "path" /remove:g *SID /l`).

    Every *icacls* command the server names carries */l*, which acts on a
    link as itself rather than on what it leads to. No command it names
    gives another owner to what another account made, or holds a name
    another account chose: a shell can run such a name as code, as
    PowerShell does `$( )` inside double quotes, or match it as a wildcard.

    A missing directory is made restricted. A directory whose permissions
    still inherit from the directory above, as on the first start after an
    installation or an upgrade from a release that did not restrict it, is
    replaced: the server makes a new directory beside it, *name~new-...*,
    restricted as it is made, closes the old one and each directory in it to
    every other account, judges everything in it, carries it all into the
    new directory as new files and directories, puts the new directory in
    the old one's place, and deletes the old one, renamed *name~old-...* on
    the way. A file or directory another account opened before then never
    reaches what the server writes later. A copy does not keep the
    read-only attribute. Any other directory is restricted in place, marked
    as unfinished, and then judged; nothing in it is made new. Either way
    the judgement refuses a link, a junction or a mount point (the server
    moves it out, as below), another
    reparse point (a file with one: replace it with a copy of itself; a
    directory: remove it with `fsutil reparsepoint delete "path"`, then
    restart the computer), a file with other names, never carried or
    moved, since a hard link has the owner of the file it names, and so
    may be another account's link to a file it may write to (the remedy is
    as above), an entry owned by any other account, one giving any other
    account permissions of its own,
    and a file whose permissions, inherited ones included, let any other
    account write to it, delete it, or change its permissions or owner, as
    a file moved in from elsewhere keeps (copy it in again, or reset them
    with `icacls "path" /reset /l`). An empty directory that became a link
    or a junction meanwhile is made again as a directory. A directory
    holding a name the server does not write is judged before anything
    changes, and a refusal then changes nothing; it is not the server's, so
    the refusal names no command for what it holds, only that the setting
    should name a directory of its own. The installer's own
    directory, *%ProgramData%\\Mochi\\world*, is not judged first: what it
    holds is judged once it is closed to every other account, as for a
    directory holding only what the server writes. A refusal in a
    restriction in place leaves the
    directory restricted and marked, so no other account can add anything
    while it is put right; one in a replacement leaves the new directory
    beside the old one, and the old one and each directory in it closed to
    every other account, its files keeping the permissions they had. Either
    says to restart the computer before following its remedy, since a
    program another account started before the restriction could still
    change what it names. The next start does the work again, a replacement
    going on from where it stopped. If another process holds an entry open,
    has it locked or mapped, a running program's file among them, or is
    deleting it, the server does not start, and names it: restart the
    computer, then start the server.

    An entry another account owns, encrypted, or made a link or a junction
    or a mount point, one the server cannot read, and any whose permissions
    keep the server out, is not the server's. Once the directory is
    restricted, the server moves each such entry out itself, renaming it as
    itself through the directory that holds it, so nothing is followed and
    nothing in it is opened, into a directory of its own, a new one for
    every move, in a holding
    directory: one the server makes beside the state directory, on the same
    volume, named *mochi-world-removed-* and a random number, found again
    by its permissions, not its name, and restricted as the state directory
    is, so that only SYSTEM, Administrators and the server's accounts can
    change it or what it holds. It moves *world.conf* or a **[tls]** file
    the same way, into a holding directory beside it, where it could have
    been planted (see **-f**). It then refuses that
    start, naming each entry moved, why, who made it and where it went:
    delete it with the command the refusal names,
    `cmd /c rmdir /s /q "place"`, which deletes the directory made for it
    and removes a link in it as itself, and reads the same at a command
    prompt and in PowerShell, whose `Remove-Item` has followed junctions;
    or, if you put it there yourself, copy it back from an elevated command
    prompt, which makes Administrators its owner. No command names what was
    moved, whose name another account may have chosen. For *world.conf*
    the refusal names the `copy` back to its path, and for a **[tls]**
    file the `copy` into the **[world]** *data* directory as this start
    restricted it, under a name nothing there has, never back to a path
    other accounts may read or put a link at, and asks you to check what
    it holds first; when that directory was not restricted, as on a volume
    that keeps no access lists, it says to copy the file into a directory
    only SYSTEM, Administrators and the server's accounts can read, and
    point the setting at it. A directory is never copied back
    itself, since the copy would carry whatever its maker put in it: copy
    back only the files you recognise, for the state directory itself into
    the new one the next start makes (start the server, stop it, copy them,
    such as *world.id*, and start it again), for one below it into one you
    make again from an elevated command prompt. The next start goes ahead
    without it. Delete the holding directory once done with what was moved
    into it. A move that fails because the account the server runs as may
    not delete there is refused: start the server as its service, or
    elevated, which can. One that fails for another reason, such as what it
    moves being in use, or for a start that is the service or elevated
    already, says what failed and to restart the computer, then start the
    server; the directory made for it is deleted. The mark is taken off last, on the directory alone. The server keeps an
    empty file, *.keep*, in each directory, and never removes it; a file at
    that name that is not one it keeps is deleted and made again, and a
    directory there is moved out. Each refusal names the directory or
    entry,
    the account and what it may do. A directory on a volume that keeps no
    access lists, such as FAT, is checked only for reparse points and is
    left as it is, with a warning. The Windows service reports itself
    running, and accepts a stop, as soon as it starts: nothing is served
    until the directories are ready, and a stop asked for meanwhile ends
    the work between two of its steps, which the next start goes on from;
    a stop before serving is logged as information, its warnings as
    warnings.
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
    Windows). Default */run/mochi/world.sock*, or
    */var/lib/mochi-run/world.sock* on macOS: the directory a Mochi server
    installed from its package shares with this server, outside its data
    directory, which stays closed to other accounts. Where no socket is
    there and */var/lib/mochi/run/world.sock* is, as beside a Mochi server
    released before the socket moved, that one is dialled. Point it
    elsewhere for a relocated directory. The socket's group permission
    (**mochi-world**, plus the **mochi** user and root) is the entire
    credential - there is no token and no TLS on a same-machine channel the
    operating system already gates.

    The package creates the **mochi-world** group, with this server's
    account in it, and adds the **mochi** account to it: a process may give
    a file only a group it is in, and the Mochi server gives the socket that
    group. Group membership is read at process start, so a Mochi server
    already running when this package is first installed takes the group at
    its next restart; until then this server cannot push its listing. A
    socket in the Mochi server's data directory is out of this account's
    reach: upgrade that server to a release that keeps it in */run/mochi*.

## [lobby]

**listen**
:   Lobby bind address. Default all interfaces.

**port**
:   Lobby TCP port. Default *4433*. One below 1024 needs the bind
    capability on Linux (see **[acme]**).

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
:   Game transport UDP port. Default *4433*. One below 1024 needs the bind
    capability on Linux (see **[acme]**).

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
    contains the certificate chain and the key together. Use a name of this
    server's own: a browser sends a name's cookies to every port of it, so
    a pair for a name a site signs users in at hands this server their
    sessions. On Windows the
    server refuses to start, and a reload keeps the pair it serves, if
    either file, or a directory on the way to it, is one it would refuse as
    *world.conf* (see **-f**), or if any other account may read the key, or
    the one file holding both; a key on a volume that keeps no access lists
    is refused too. The refusal names the account. A refused reload is
    warned of once for each change and each new reason, and the files are
    checked again when either changes, and a minute after the last check, so
    a pair whose owner or permissions are put right is loaded without a
    restart; while the old pair is served it is
    warned of again when it is due for renewal, in the last third of its
    validity, and when it expires.
    Copy both into the [world] data directory, which only the server and
    Administrators may read or change, and delete the originals; the
    refusal names that `copy`. A file moved there, or whose permissions are
    reset, is the same file, and keeps every handle another account opened
    to it while it could: only a copy is a new one.

    A Mochi server on the same Linux or macOS machine obtains and renews the
    certificate of each name its *mochi.conf* keeps for this server in
    **[web]** *share*, and copies it, and no other, for this server: the
    private key and chain in one file, */run/mochi/certificates/<domain>.pem*
    (*/var/lib/mochi-run/certificates/<domain>.pem* on macOS;
    *<domain>+rsa.pem* for the RSA certificate it serves clients without
    ECDSA), mode 0640 in the **mochi-world** group (**\_mochi-world** on
    macOS), in a directory that group may pass through and not list. The
    name is this server's alone, such as *world.example.org* beside a Mochi
    server at *example.org*: the Mochi server serves nothing under it and
    refuses to share a name it serves, since a browser sends a name's
    sign-in cookies to every port of it. Players reach this server at that
    name. A renewal replaces the copy whole, and this server picks it up
    without a restart. Point both keys at it:

        [tls]
        certificate = /run/mochi/certificates/world.example.org.pem
        key = /run/mochi/certificates/world.example.org.pem

    The Mochi server makes the copies only while the **mochi-world** group
    exists and its own account is a member, which it takes at its next
    start. At each start, and each day, it makes any copy that is missing,
    and removes the copy of a domain no longer named, of a certificate it no
    longer holds, and of one that has expired. Its ACME
    cache itself, *<data>/certificates*, is the **mochi** account's alone,
    which this server's account cannot read: a [tls] setting naming a file
    there stops the server from starting. On Windows the Mochi server makes
    no copy: a world server beside it uses [acme], which needs port 80, taken
    by the Mochi server while it serves HTTPS, or a pair the operator
    supplies, copied into the [world] data directory.

## [acme]

**hosts**
:   Comma-separated hostnames to obtain Let's Encrypt certificates for.
    Enables the built-in ACME client: certificates are obtained and renewed
    automatically. Validation uses HTTP-01, so port 80 must be reachable
    from the internet. Ignored when [tls] certificate is set.

    On Linux an unprivileged account binds port 80 only with the bind
    capability, CAP_NET_BIND_SERVICE, which the packages' unit does not
    grant. The deb and rpm packages add it in a drop-in,
    */etc/systemd/system/mochi-world.service.d/acme.conf*, when **hosts** is
    set, [tls] certificate is not, and no Mochi server is on the machine:
    none of */usr/sbin/mochi-server*, */var/lib/mochi*, */run/mochi* and the
    [mochi] socket is there. A later install or upgrade removes it once that
    no longer holds. The package's drop-in is known by its first line; a
    file of that name without it is the operator's, never changed or
    removed. After setting **hosts**, run `dpkg-reconfigure mochi-world`,
    or reinstall the rpm, or write a drop-in of your own, then restart the
    server:

        [Service]
        AmbientCapabilities=CAP_NET_BIND_SERVICE
        CapabilityBoundingSet=CAP_NET_BIND_SERVICE

    The same drop-in serves a [lobby] or [transport] port set below 1024,
    which the packages never grant. Beside a Mochi server this server keeps
    no such capability, however it was given: a world server that may bind
    ports below 1024 could take the Mochi server's while it restarts, obtain
    a certificate for its domain, and collect its users' sign-in cookies. At
    each start it drops the capability from every thread unless it binds a
    port below 1024 itself and none of those paths is there, and logs which;
    a drop that fails while the capability is still held stops the start.
    Installing or upgrading a Mochi server's deb or rpm removes the
    package's drop-in and restarts a running world server that was started
    able to bind ports below 1024, so it gives that up at once.
    Beside a Mochi server, use [tls] with its copy instead. On macOS any
    account may bind ports below 1024, so this protection is Linux only.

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
    (*world.id*), owned by the server's account. Purging the package, or the
    macOS uninstaller, removes it; the server is then listed as a new one.
    The accounts are kept.

*/run/mochi/world.sock*, */var/lib/mochi-run/world.sock*
:   A co-located Mochi server's world socket, on Linux and macOS, for
    **[world]** *public* (see **[mochi]**).

*/run/mochi/certificates/<domain>.pem*, */var/lib/mochi-run/certificates/<domain>.pem*
:   A co-located Mochi server's copy of the certificate it keeps for this
    server under *domain*, named in its **[web]** *share*, for **[tls]** (see
    above).

*/usr/lib/systemd/system/mochi-world.service*
:   systemd unit shipped by the deb/rpm packages. It grants no capability,
    and starts after a co-located Mochi server. Override it with a drop-in
    under */etc/systemd/system/mochi-world.service.d/*, which an upgrade
    leaves alone, but for the package's own *acme.conf*.

*/etc/systemd/system/mochi-world.service.d/acme.conf*
:   The bind capability for **[acme]** on a machine without a Mochi server,
    added and removed by the deb and rpm packages (see **[acme]**).

# SEE ALSO

**mochi-server**(8)
