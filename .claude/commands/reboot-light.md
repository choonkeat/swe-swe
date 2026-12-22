Light reboot of the swe-swe stack: no pre-restart smoke test, no graceful
end_session ceremony -- just clear stray containers, then let the host
restart-loop redeploy us (any death of our container makes its foreground
`swe-swe up` return, and the loop then runs down -> init -> build
--no-cache -> up).

Steps:

-1. Before going down: check the host restart loop is running the CURRENT
   restart-loop2.sh. bash parses the whole `while true` loop once at start,
   and `sed -i` / editor saves replace the file, so edits made after the
   loop started (e.g. the --tunnel-server-url port) are silently ignored.

       docker run --rm --privileged --pid=host alpine:latest \
         nsenter -t 1 -m -u -i -n -- sh -c \
         'ls -l /proc/$(pgrep -f "^bash .*restart-loop2" | head -1)/fd/255'

   If the target ends in `(deleted)`, the loop is stale: do NOT reboot the
   normal way (it would redeploy with the old settings). Tell the user to
   restart the loop instead: on the host, `screen -r`, Ctrl-C (this stops
   the stack), then from /home/app/workspace/swe-swe re-run
   `bash .swe-swe/restart-loop2.sh` with the usual exports.

0a. Run `make build` in /workspace. The restart loop deploys
    dist/swe-swe.linux-amd64 as it is and never compiles it, so without
    this the reboot brings back old code. First check that /workspace is on
    main, and tell the user about uncommitted changes under cmd/, because
    they would be deployed too. Stop and report if the build fails.

0. If `.swe-swe/refresh-browser-backend.sh` exists, run it first
   (`bash .swe-swe/refresh-browser-backend.sh`). The browser backend lives
   outside the compose project, so the loop's rebuild never touches it;
   without this, Agent View keeps serving an old page. Stop and report if
   it fails.
1. Identify our own container: `SELF=$(hostname)` (the in-container
   hostname IS our container id).
2. List everything: `docker ps -a --format '{{.ID}} {{.Names}} {{.Status}}'`.
   The kill list = every container EXCEPT our own id and these PROTECTED
   names, which are long-lived host services, not strays:
   - `swe-swe-tunneld`
   - `swe-swe-browser-backend`
   NEVER kill a protected container. `--restart=always` does NOT re-apply
   after an explicit `docker kill`/`docker stop`, so killing one leaves it
   Exited(137) indefinitely -- for the browser backend that silently takes
   down Agent View and the MCP browser for every session.
3. Tell the user (send_message) what is on the kill list and that our own
   container dies last -- this session included; other live sessions in it
   will disconnect abruptly and can be resumed later via
   /swe-swe:recordings-list-orphaned. Wait for their go-ahead ONLY if the
   kill list contains something unexpected (not obviously a test/e2e
   leftover); otherwise proceed.
4. Kill the strays: `docker kill <ids>` (kill, not stop -- they are
   leftovers by definition).
5. Send a final chat message ("rebooting now, back in a few minutes --
   the rebuild takes a while"), then kill our own container:
   `docker kill $SELF`. Expect this command to never return.

After the stack is back, confirm the protected services survived:
`docker ps --format '{{.Names}} {{.Status}}' | grep -E 'tunneld|browser-backend'`.
If `swe-swe-browser-backend` is Exited, `docker start swe-swe-browser-backend`
and verify with an MCP browser navigate.
