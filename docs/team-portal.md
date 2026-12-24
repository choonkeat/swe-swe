# Team portal: open your teammates' sessions

With a team portal, everyone on the team sees the sessions the others share,
and can open them from their own swe-swe: the terminal, the chat, Preview,
Files and Agent View. The agent keeps running on its owner's machine.

One swe-swe **hosts** the portal. The others **join** it. Joined machines only
make outgoing connections, so a laptop behind a home router can join, and two
joined machines never need to reach each other.

## Set it up

On the machine that hosts, which must have an address the others can open:

1. Open **Settings** on the homepage and find **Team portal**.
2. Give the machine a name, check the address, and press **Host**.
3. Press **Copy link** and send the link to your team.

On every other machine: open the same section, paste the link, press **Join**.

The link stays the same until you press **Regenerate link**. After that, the
old link stops working and everyone has to join again with the new one.

> **Anyone with the link has full control of every shared session**, including
> its terminal, on the machine it runs on. Send it like a password. If it gets
> out, regenerate it.

### Name a machine

The name is what your team sees on each session ("On Ann's laptop"). It starts
as the name you logged in with, as in "Ann's machine". If you leave it empty, the section says which
name your team sees instead. To change it later, edit it in the same section and press
**Save name**. Nobody is disconnected. If the host runs an older swe-swe, the
team sees the new name after this machine next reconnects.

## Share a session

Tick **Shared on {address}** in the New Session dialog, or later in the
session's settings. The box starts as your last choice for that repo. Nothing
is shared until you tick it. Unticking it closes the session for everyone else;
it keeps running for you.

The assistant chat on the homepage always starts private. Share it in its
session's settings if you want to.

## Open a teammate's session

Shared sessions are listed under **Shared by your team** on the homepage. Press
**Open**. The header shows whose machine it runs on.

- What you type and change happens on the owner's machine: a file edited in
  Files is their file.
- In the chat, your messages have "from Ann's machine" above them, for everyone,
  in the saved chat log and for the agent. It is the machine's name at the time.
  Messages typed on the owner's machine have no name. This needs a current
  swe-swe and agent-chat on the owner's machine; if only the host is older, it
  says "from a teammate".
- Your saved logins and signing keys are not sent to it.
- **Leave** closes it on your machine only. **End** ends it for everyone.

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
