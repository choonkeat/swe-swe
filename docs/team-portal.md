# Team portal: open your teammates' sessions

With a team portal, everyone on the team sees the sessions the others share,
and can open them from their own swe-swe: the terminal, the chat, Preview,
Files and Agent View. The agent keeps running on its owner's machine.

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

> **Anyone with the link has full control of every shared session**, including
> its terminal, on the machine it runs on. Send it like a password. If it gets
> out, regenerate it.

> **A shared session is not fully walled off from the rest of its machine.** One
> you shared from the New Session dialog runs locked, in its own copy of the
> repo, but its agent can still use the swe-swe tools on your other sessions. One
> you shared later, in its settings, is not locked at all: its agent and terminal
> can reach the machine's other repos and sessions. Share only from a machine
> where that is fine.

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

## Share a session

Tick **Shared on {address}** in the New Session dialog, or later in the
session's settings. The box starts as your last choice for that repo. Nothing
is shared until you tick it. Unticking it closes the session for everyone else;
it keeps running for you.

Shared from New Session, a session works in its own copy of the repo, with
committed files only: no uncommitted changes, `.env` and the like. Push from
there to get the work out. It has to be a Claude or shell session in a git repo,
on Linux 6.7 or newer; otherwise you get an error. Agent View, Fork and Resume do
not work in it yet.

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

- What you type and change happens on the owner's machine: a file edited in
  Files is their file.
- In the chat, everyone's messages carry their username and icon, also in the
  saved chat log and for the agent, and you see who is typing. This needs a
  current swe-swe and agent-chat 0.28.0 or later on the owner's machine.
- Your saved logins and signing keys are not sent to it. The email saved with
  your git login is passed to the agent so it can credit you in commits, and it
  is not shown in the chat; this needs agent-chat 0.34.0 or later on the
  owner's machine.
- **Leave**, in the session's settings, closes it on your machine only. **End**
  ends it for everyone.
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
| {machine} is not connected to {address} right now | The owner's machine is off or offline. The session comes back with it. |
| It has ended / it is not shared any more | Ask the owner to share it again, or start your own. |
| The host refused the team key | The link was regenerated. Ask for the new one and join again. |
| This machine does not trust the host's certificate | The host uses a self-signed certificate. Give it a trusted one, or install its certificate on this machine. |
| The host asks for a login on the portal address | The host's swe-swe was set up before this feature. On the host, run `swe-swe init` again and restart. |
| {machine} runs swe-swe X, this machine runs Y | Only a warning. If something does not work, update the older one. |

Everything passes through the host, so its connection sets the speed. Large
downloads make way for typing.

## See also

- [ADR-0047](adr/0047-team-portal-is-a-role.md) -- why this is not a separate service
