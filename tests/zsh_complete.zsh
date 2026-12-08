#!/usr/bin/env zsh
# Prints what zsh's Tab offers for a command line, one match per line:
#   zsh -f tests/zsh_complete.zsh <dir with _beam> 'beam -t '
# zsh only completes inside its line editor, so this runs an interactive zsh on a pty,
# loads compinit with the completions folder on fpath, and records every match that
# reaches compadd. (After the approach of zsh-capture-completion.)
emulate -L zsh
zmodload zsh/zpty || exit 3
fdir=$1 line=$2

zpty z zsh -f -i
setup=$(mktemp) || exit 3
cat >$setup <<EOF
PROMPT=
fpath=(${(q)fdir} \$fpath)
autoload -Uz compinit && compinit -u -D
bindkey '^M' undefined
bindkey '^J' undefined
bindkey '^I' complete-word
zstyle ':completion:*' list-grouped false
zstyle ':completion:*' insert-tab false
__mark() { print -r -- '<<CAPTURE>>' }
compprefuncs=(__mark)
comppostfuncs=(__mark exit)
compadd() {
  if [[ \${@[1,(i)(-|--)]} == *-(O|A|D)\ * ]]; then builtin compadd "\$@"; return; fi
  local -a __hits
  builtin compadd -A __hits "\$@"
  (( \$#__hits )) && print -rl -- \$__hits
  builtin compadd "\$@"
}
print -r -- READY
EOF
zpty -w z "source ${(q)setup}"
local out
repeat 20; do
  zpty -r -t z out 2>/dev/null && [[ $out == READY* ]] && break
  sleep 0.1
done
zpty -w -n z "$line"$'\t'

integer on=0
local all
while zpty -r z out; do all+=$out; done
rm -f $setup
for out in ${(f)all//$'\r'/}; do
  if [[ $out == *'<<CAPTURE>>'* ]]; then
    (( on++ )) && break
    continue
  fi
  (( on )) && [[ -n $out ]] && print -r -- $out
done
exit 0
