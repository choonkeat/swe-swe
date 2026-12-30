# Team portal: open your teammates' sessions

With a team portal, everyone on the team sees the sessions the others share,
and can open them from their own swe-swe as a **guest**: watch the terminals
and Agent View, edit files, use the app in Preview, and chat with the people
there. The agent keeps running on its owner's machine and takes instructions
only from someone logged in there.

One swe-swe **hosts** the portal. The others **join** it. Joined machines only
make outgoing connections, so a laptop behind a home router can join, and two
joined machines never need to reach each other.

## Set it up

On the machine that hosts, which must have an address the others can open:

1. Open **Settings > Team portal** on the homepage.
2. Type your name if it asks for one, name the machine, check the address, and
   press **Host**.
3. Press **Copy link** and send the link to your team.

On every other machine: open the same section, paste the link, press **Join**.

The link stays the same until you press **Regenerate link**. After that, the
old link stops working and everyone has to join again with the new one.

> **Anyone with the link sees every shared session**: its terminals, its chat,
> and every file its Files pane shows, including ones like `.env`. Send it like a
> password. If it gets out, regenerate it.

### What a guest can do

Everybody who opens a session through the portal is a guest in it. There is
nothing to choose when you share.

| Where | A guest can | A guest cannot |
|-------|-------------|----------------|
| Chat | Read, write to the people there, attach files | Reach the agent: it does not see what guests write |
| Files | Read and edit any file the Files pane can edit | Edit unseen: each edit shows in the chat. Add or delete files |
| Preview | Use the session's app, and the one you pinned | Open other ports of your machine, or change the pinned app |
| Agent View | Watch | Click, type, paste |
| Terminal, Agent Terminal | Watch | Type, or open a Terminal you have not opened |
| Session | Leave | End or rename it, or change its settings |

To pass on what a guest wrote, choose **Draft reply** in the menu of their
message: it is quoted in your text box, and the agent gets it from you.

When a guest saves a file, the chat shows it among their messages: "Edited
README.md, +2 -1". Open it to see the change, and press **Undo** to put the file back.

- The agent is not told, but it works with the files as they are now. An edit to
  something that runs, or to `CLAUDE.md`, takes effect at once, and Undo does not
  take back what already ran.
- Saves of one file by one guest within five minutes are one edit.
- If the file has changed since, Undo says so and leaves it as it is.
- Undo lasts as long as the session, or until its guests' edits take more than
  20 MB of memory; then the oldest lose it.
- Without a chat that can show the edit, the save is refused.

Your machine checks all of this itself, so it also holds for a guest whose
swe-swe is older. It does need a current swe-swe **on the machine that shares**:
one from before these rules (2.49.0 or older) gives everyone on the portal full
control. So a host refuses to connect such a machine at all until it is updated,
and lists it on its homepage and under **Settings > Team portal**. The host must
itself be newer than 2.49.0 to do this. An up-to-date host also refuses 2.50.0,
which cannot prove which machine it is. Preview is the real
app, so a guest can do there whatever the app lets its visitors do.

### Your name and icon

Set them under **Settings > Profile** on the homepage. Shared chats show them
beside your messages, on every session you open in this browser. Another
browser, such as your phone's, has its own.

### Name a machine

The name is what your team sees on each session ("On Ann's laptop"). It starts
from your username, as in "Ann's machine". If you leave it empty, the section says which
name your team sees instead. To change it later, edit it in the same section and press
**Save name**. Nobody is disconnected. If the host runs an older swe-swe, the
team sees the new name after this machine next reconnects.

Each machine also has an identity of its own, which it proves each time it
connects, so no other machine can take its place on the portal. It is kept in
swe-swe's home directory. A machine that lost it, or was installed again, joins
as a new one with the same link; there is nothing to reset. The host remembers
which machine shared a session or recording first and shows it for that machine
only, until the link is regenerated.

Two machines are never shown under the same name. The first one to use a name
keeps it, and another one that picks it is shown with a number, as in "Ann's
machine (2)"; its own settings say so. The host's name always stays its own.
Capitals and spaces make no difference, but letters of another alphabet that
look alike do. A name is free again when its machine picks another one or has
not connected for 30 days, or when the link is regenerated. Until then a machine
that was installed again gets a number too; it can pick another name.

## Share a session

Tick **Shared on {address}** in the New Session dialog, or later in the
session's settings. The box starts as your last choice for that repo. Nothing
is shared until you tick it. Unticking it closes the session for everyone else;
it keeps running for you.

The assistant chat on the homepage always starts private. Share it in its
session's settings if you want to.

On the homepage, the card of a session you share says **Shared on {address}**.
**Change** next to it opens the session's settings, where you untick the box.
The card adds "(offline)" while this machine is not connected to the portal.
The session's own page says the same in its header; click it to change it.

## Open a teammate's session

Your team's sessions are listed under **Shared on {address}** on the homepage.
Press **Join Session**. The header shows whose machine it runs on. **Preview**
opens the session's app in a new tab; it is there while the app is running, if
the owner's swe-swe is recent enough to say so.

- You are a guest there: see [What a guest can do](#what-a-guest-can-do).
- In the chat, everyone's messages carry their username and icon, also in the
  saved chat log, and you see who is typing. Yours are marked "not sent to the
  agent". If the owner's agent-chat is too old to keep them from the agent, you
  can only read the chat, and the page says so.
- The terminals have the size they have on the owner's machine, in smaller
  letters if your window is smaller.
- Your saved logins and signing keys are not sent to it. The email saved with
  your git login is: if the user quotes you to the agent, the agent gets it with
  the quote, so it can credit you in commits. It is not shown in the chat.
- Preview, Agent Chat, Files and Agent View come from the owner's machine, so
  your swe-swe shows them only on addresses of their own, away from your login.
  If your browser can reach just one address of your swe-swe (`-single-port`, or
  a firewall that blocks the other ports), you can only watch the terminals.
  **Proceed anyway (dangerous)** shows the rest too, but then the owner's
  machine can control everything in your swe-swe. It lasts until you leave the
  session or your swe-swe restarts.
- **Leave**, in the session's settings, closes it on your machine only.
- A teammate's session you open takes up a place on your machine, as one of
  your own does, until you leave it. With every place taken (20 unless you
  changed the preview ports), **New Session** and **Join Session** are disabled,
  and the homepage offers **Leave** on the sessions you have open.

## Recordings of shared sessions

When a shared session ends, its recording is listed on everyone's homepage
under **Recordings shared on {address}**, with the name of the machine it is on.
**Chat**, **Terminal** and **Agent** play what was recorded. This takes up no
place on your machine.

- **The recording covers the whole session**, also what happened before you
  shared it. To keep it private, untick **Shared on {address}** before the
  session ends. If a session stops by itself, by a crash or a restart, what was
  ticked then counts.
- The recording stays on its owner's machine and plays from there, so it is
  listed only while that machine is connected.
- **Stop sharing** on the recording's card takes it off everyone's homepage.
  Anyone on the portal can do this, for any recording. It cannot be shared
  again after that. The owner's machine keeps the recording.
- Only the owner can keep, rename, delete or resume it. When it is deleted, by
  hand or after the usual 14 days, it is gone for everyone.
- Up to 200 recordings per machine are listed, the newest first.
- The owner's machine, the host and yours all need a swe-swe that has this.
  Recordings made before the owner's machine got it are not listed.

## When something is wrong

| Message | What to do |
|---------|------------|
| Trying to reach {address}... | The host is off or unreachable. It is retried until it works, and open sessions come back by themselves. |
| The swe-swe on this machine is too old for this team portal | Update swe-swe on this machine. Until then nothing on it is shared, and it cannot open teammates' sessions. An older swe-swe shows this inside "Trying to reach {address}...", and its shared sessions say "(offline)". |
| {machine} was refused: its swe-swe is too old | Shown on the host. Ask that machine's owner to update swe-swe. It connects by itself afterwards. |
| {machine} is not connected to {address} right now | The owner's machine is off or offline. The session comes back with it. |
| It has ended / it is not shared any more | Ask the owner to share it again, or start your own. |
| The host refused the team key | The link was regenerated. Ask for the new one and join again. |
| This machine does not trust the host's certificate | The host uses a self-signed certificate. Give it a trusted one, or install its certificate on this machine. |
| This portal requires a client certificate, and this machine has none | The portal's server uses mTLS. This machine shows the certificate of its [tunnel](tunnel-explained.md#mtls-when-the-tunnel-server-requires-client-certificates), so set that up. Portals that do not ask for one need none. |
| The portal did not accept this machine's client certificate, or it expired | Get a new certificate from whoever runs the portal's server. It is used at the next try, without a restart. |
| The host asks for a login on the portal address | The host's swe-swe was set up before this feature. On the host, run `swe-swe init` again and restart. |
| Page from ... not shown | Your browser reaches just one address of your swe-swe. Open the other ports, or use a [tunnel](tunnel-explained.md). |
| {machine} runs swe-swe X, this machine runs Y | Only a warning. If something does not work, update the older one. |

Everything passes through the host, so its connection sets the speed. Large
downloads make way for typing.

## See also

- [ADR-0047](adr/0047-team-portal-is-a-role.md) -- why this is not a separate service
- [ADR-0049](adr/0049-portal-guests-observe-and-chat.md) -- why guests observe and chat
