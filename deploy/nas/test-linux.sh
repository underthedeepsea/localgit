#!/bin/bash
# Run ONLY inside a disposable, network-isolated container with tmpfs test volumes.
set -euo pipefail
[[ -f /.dockerenv ]] || exit 91
for d in /nas /legacy /run/orbit-key /run/orbit /tmp; do
  mountpoint -q "$d" && [[ $(stat -f -c %T "$d") == tmpfs ]] && [[ -z "$(ls -A "$d")" ]] || exit 91
done
umask 077
export HOME=/tmp/client GIT_TERMINAL_PROMPT=0
mkdir "$HOME"
secret=/run/orbit-key/password
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$secret"
chmod 0400 "$secret"
cp "$secret" /tmp/key
chown 10001:10001 /nas
chmod 0700 /legacy /nas
localgit admin -data /legacy -user vaulttester -create -credentials /tmp/creds
git init -q --bare --initial-branch=main /legacy/repos/vaulttester/nebula-private.git
git init -q --initial-branch=main /tmp/code
cd /tmp/code
git config user.name internal-author
git config user.email dev@example.test
echo source-sensitive-95d72 > concealed-file.go
git add .
git commit -qm history-sensitive-43d71
git push -q /legacy/repos/vaulttester/nebula-private.git main
first=$(git rev-parse HEAD)
printf '{"Releases":{"vaulttester/nebula-private":{"v1":{"Title":"release-sensitive-73a80","Notes":"notes-sensitive-1ffd2","Author":"vaulttester","Tag":"v1","Commit":"%s"}}}}' "$first" >/legacy/state.json
chown -R 10001:10001 /legacy
fail() { echo "failed: $1" >&2; exit 1; }
reject() { if "$@" >/tmp/rejected 2>&1; then fail "unexpected success $*"; fi; }
reject orbit-nas serve
mkdir /nas/.pending
reject orbit-nas migrate
rmdir /nas/.pending
reject orbit-nas migrate
mount -o remount,ro /legacy
orbit-nas migrate
reject orbit-nas migrate
reject orbit-nas init
orbit-nas verify
mv "$secret" /run/orbit-key/old
reject orbit-nas serve
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$secret"
chmod 0400 "$secret"
reject orbit-nas verify
! findmnt -n -M /run/orbit/plain -t fuse.gocryptfs || fail "unlocked with wrong key"
mv /run/orbit-key/old "$secret"
echo 'PASS: migration, read-only remount, missing/wrong key, overwrite protection'
cat >/tmp/ask <<'ASK'
#!/bin/sh
sed -n '3s/^.*  //p' /tmp/creds
ASK
chmod 0700 /tmp/ask
export GIT_ASKPASS=/tmp/ask
url=http://vaulttester@127.0.0.1:8080/git/vaulttester/nebula-private.git
start() {
  orbit-nas serve >/tmp/orbit-log 2>&1 &
  service=$!
  for ((i=0;i<150;i++)); do
    if ! kill -0 "$service" 2>/dev/null; then cat /tmp/orbit-log;fail start;fi
    if (exec 3<>/dev/tcp/127.0.0.1/8080) 2>/dev/null;then return;fi
    sleep .1
  done
  fail startup
}
stop() {
  kill -TERM "$service"
  wait "$service" || [[ $? == 143 ]] || fail shutdown
  if findmnt -n -M /run/orbit/plain -t fuse.gocryptfs;then fail "mount not closed";fi
}
scan() {
  local probe='vaulttester|nebula-private|source-sensitive|concealed-file|internal-author|history-sensitive|release-sensitive|notes-sensitive|fresh-push|state.json|.localgit-v1|/repos/|/accounts/'
  if find /nas -print | grep -E "$probe" >/dev/null;then fail "NAS name leak";fi
  if grep -aERq "$probe" /nas;then fail "NAS content leak";else [[ $? == 1 ]] || fail "NAS scan error";fi
  if grep -aRFq -f /tmp/key /nas /tmp/orbit-log;then fail "key leak";else [[ $? == 1 ]] || fail "key scan error";fi
}
start
findmnt -n -M /run/orbit/plain -t fuse.gocryptfs >/dev/null || fail "readiness mount check"
exec 4<>/dev/tcp/127.0.0.1/8080
printf 'GET /login HTTP/1.0\r\nHost: 127.0.0.1:8080\r\n\r\n' >&4
read -r _ status _ <&4
exec 4>&-
[[ "$status" == 200 ]] || fail "readiness HTTP check"
if GIT_ASKPASS=/bin/false GIT_TERMINAL_PROMPT=0 git ls-remote "${url/vaulttester@/}" >/dev/null 2>&1;then fail "anonymous clone";fi
reject orbit-nas verify
if flock -n /nas/.orbit.lock true; then fail "no writer lock"; fi
setpriv --reuid=10001 --regid=10001 --clear-groups grep -q 'notes-sensitive' /run/orbit/plain/data/state.json
app=
for proc in /proc/[0-9]*/comm; do
 if [[ "$(cat "$proc" 2>/dev/null)" == localgit ]]; then app=${proc%/comm}; app=${app##*/}; break; fi
done
grep -q '^Uid:[[:space:]]*10001' "/proc/$app/status"
grep -Eq '^CapEff:[[:space:]]*0+$' "/proc/$app/status"
grep -Eq '^NoNewPrivs:[[:space:]]*1' "/proc/$app/status"
scan
git clone -q "$url" /tmp/clone
cmp /tmp/clone/concealed-file.go concealed-file.go
echo fresh-push-59fa0 >>concealed-file.go
git commit -qam fresh-push-31066
git push -q "$url" main
scan
stop
scan
start
git clone -q "$url" /tmp/restarted
cmp /tmp/restarted/concealed-file.go concealed-file.go
[[ $(git rev-parse HEAD) == "$(git -C /tmp/restarted rev-parse HEAD)" ]]
git -C /tmp/restarted fsck --full
stop
start
helper=''
for proc in /proc/[0-9]*/comm; do
 if [[ "$(cat "$proc" 2>/dev/null)" == gocryptfs ]] && grep -Eq "^PPid:[[:space:]]*$service$" "${proc%/comm}/status"; then
   helper=${proc%/comm}; kill -KILL "${helper##*/}"; break
 fi
done
[[ -n "$helper" ]] || fail 'missing test helper'
if wait "$service"; then fail "service survived a lost FUSE process"; fi
if (exec 3<>/dev/tcp/127.0.0.1/8080) 2>/dev/null; then fail "open after mount loss";fi
scan
echo 'PASS: readiness, anonymous access rejected, failed closed after FUSE loss'
echo 'PASS: exclusive lock, dropped capabilities, authenticated clone, Git push, live and offline raw-volume checks, shutdown, restart and Git fsck'
