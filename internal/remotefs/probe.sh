# go-ssh file panel probe. Runs as "exec /bin/sh -s" in its own SSH session,
# so $PPID is the server's per-connection process and the interactive shell
# is our sibling. Go prepends GOSSH_PID, GOSSH_HINT, GOSSH_MODE, GOSSH_MAX.
#
# It may also run as root through sudo (see internal/conn/sudo.go); then sudo sits between
# this script and the per-connection process.
#
# Output: header lines "@key value", then in list mode "@ls" followed by one
# NUL-terminated record per entry: <kind><w><name>, kind one of d L l x f o,
# w is "w" when this user may write the entry and "-" otherwise.
# A lone "T" record means the listing was cut off at GOSSH_MAX entries.

PATH=$PATH:/usr/sbin:/sbin:/usr/bin:/bin

notty() {
	case $1 in '' | '?' | '??' | '-') return 0 ;; esac
	return 1
}

# cwdof PID prints the working directory of PID, if this user may read it.
cwdof() {
	[ -n "$1" ] && [ "$1" -gt 0 ] 2>/dev/null || return 1
	if [ -e "/proc/$1/cwd" ]; then
		(cd -P "/proc/$1/cwd" 2>/dev/null && pwd -P) && return 0
	fi
	d=$(lsof -a -p "$1" -d cwd -Fn 2>/dev/null | sed -n 's/^n//p' | head -n 1)
	[ -n "$d" ] || return 1
	printf '%s\n' "$d"
}

# The server's per-connection process: our parent, or sudo's.
pp=$PPID
i=0
while [ -n "$SUDO_UID" ] && [ "$i" -lt 4 ]; do
	case $(ps -o comm= -p "$pp" 2>/dev/null) in
	sudo | */sudo) pp=$(ps -o ppid= -p "$pp" 2>/dev/null | tr -d ' ') ;;
	*) break ;;
	esac
	i=$((i + 1))
done
[ -n "$pp" ] || pp=$PPID

sp=$GOSSH_PID
if [ -n "$sp" ] && ! kill -0 "$sp" 2>/dev/null; then
	sp=
fi

# The interactive shell: a sibling of this script that owns a terminal.
if [ -z "$sp" ]; then
	sp=$(sshd=$pp; ps -A -o pid= -o ppid= -o tty= 2>/dev/null | while read -r p pp tt; do
		if [ "$pp" = "$sshd" ] && [ "$p" != "$$" ] && ! notty "$tt"; then
			echo "$p"
			break
		fi
	done)
fi
if [ -z "$sp" ] && [ -r "/proc/$pp/task/$pp/children" ]; then
	for p in $(cat "/proc/$pp/task/$pp/children"); do
		[ "$p" = "$$" ] && continue
		case $(readlink "/proc/$p/fd/0" 2>/dev/null) in
		/dev/pts/* | /dev/tty*)
			sp=$p
			break
			;;
		esac
	done
fi

# Follow the terminal's foreground job, so a nested shell is tracked too.
fg=
if [ -n "$sp" ]; then
	fg=$(ps -o tpgid= -p "$sp" 2>/dev/null | tr -d ' ')
	if [ -z "$fg" ] && [ -r "/proc/$sp/stat" ]; then
		st=$(cat "/proc/$sp/stat")
		st=${st##*) }
		set -- $st
		fg=$6
	fi
fi

# Only the program in the terminal's foreground is asked for: "@fg name"
# and "@fgpid pid", "?" if it cannot be told, or nothing without a terminal. A shell that runs
# a script or -c is "name script". sudo may run a shell on a terminal of its
# own; then the foreground of that inner terminal counts.
if [ "$GOSSH_MODE" = fg ]; then
	printf '@pid %s\n' "$sp"
	[ -n "$fg" ] || exit 0
	if [ "$fg" != "$sp" ]; then
		# pid, parent and terminal's foreground group of every process; the
		# ps of busybox does not know the latter.
		in=$(if [ -r /proc/self/stat ]; then
			cat /proc/[0-9]*/stat 2>/dev/null | sed -n 's/^\([0-9]*\) (.*) [A-Za-z] \([0-9]*\) [0-9]* [0-9]* [-0-9]* \([-0-9]*\) .*/\1 \2 \3/p'
		else
			ps -A -o pid= -o ppid= -o tpgid= 2>/dev/null
		fi | awk -v p="$fg" '
			$3 + 0 > 0 {
				tp[$1] = $3
				if (!($2 in kid) || $1 + 0 > kid[$2] + 0) kid[$2] = $1
			}
			END {
				for (i = 0; i < 64 && (p in kid); i++) p = kid[p]
				print tp[p]
			}')
		[ -n "$in" ] && fg=$in
	fi
	c=$(cat "/proc/$fg/comm" 2>/dev/null)
	[ -n "$c" ] || c=$(ps -o comm= -p "$fg" 2>/dev/null)
	c=${c##*/}
	c=${c#-}
	case $c in
	*sh)
		if [ "$fg" != "$sp" ]; then
			args=$(cat "/proc/$fg/cmdline" 2>/dev/null | tr '\0' ' ')
			[ -n "$args" ] || args=$(ps -o args= -p "$fg" 2>/dev/null)
			set -f
			set -- $args
			[ $# -gt 0 ] && shift
			for a in "$@"; do
				case $a in -c) c="$c script" && break ;; -*) ;; *) c="$c script" && break ;; esac
			done
		fi
		;;
	esac
	printf '@fgpid %s\n@fg %s\n' "$fg" "${c:-?}"
	exit 0
fi

# A root shell the login user started in the terminal ("sudo su", "sudo -i",
# "su -"): from the foreground job go down to its newest descendant (sudo
# may run the shell on a terminal of its own), then up towards the login
# shell, and take the first shell running as root. Only reported for a
# login user other than root.
rsh=
me=${SUDO_UID:-$(id -u)}
if [ -n "$fg" ] && [ "$fg" != "$sp" ] && [ "$me" != 0 ]; then
	rsh=$(ps -A -o pid= -o ppid= -o uid= -o comm= 2>/dev/null | awk -v fg="$fg" -v sp="$sp" '
		{
			c = $4; sub(/^-/, "", c); n = split(c, part, "/")
			up[$1] = $2; uid[$1] = $3; comm[$1] = part[n]
			if (!($2 in kid) || $1 + 0 > kid[$2] + 0) kid[$2] = $1
		}
		END {
			p = fg
			for (i = 0; i < 64 && (p in kid); i++) p = kid[p]
			for (i = 0; i < 64 && p != "" && p != sp && p + 0 > 1; i++) {
				if (uid[p] == 0 && comm[p] ~ /^(sh|bash|zsh|fish|dash|ksh|mksh|ash|yash|tcsh|csh)$/) {
					print p
					exit
				}
				p = up[p]
			}
		}')
fi
[ -n "$rsh" ] && printf '@root 1\n@rpid %s\n' "$rsh"

dir=
src=
for p in $rsh $fg $sp; do
	if d=$(cwdof "$p"); then
		dir=$d
		src=shell
		break
	fi
done
if [ -z "$dir" ] && [ -n "$GOSSH_HINT" ] && [ -d "$GOSSH_HINT" ]; then
	dir=$GOSSH_HINT
	src=osc7
fi
if [ -z "$dir" ]; then
	dir=${HOME:-/}
	src=home
fi
printf '@pid %s\n@src %s\n@home %s\n@cwd %s\n' "$sp" "$src" "$HOME" "$dir"
[ "$GOSSH_MODE" = cwd ] && exit 0

if [ ! -d "$dir" ]; then
	printf '@err missing\n'
	exit 0
fi
if ! cd "$dir" 2>/dev/null; then
	printf '@err denied\n'
	exit 0
fi
if [ ! -r . ]; then
	printf '@err unreadable\n'
	exit 0
fi

printf '@ls\n'
n=0
for f in .* *; do
	case $f in . | ..) continue ;; esac
	if [ -L "$f" ]; then
		if [ -d "$f" ]; then k=L; else k=l; fi
	elif [ -d "$f" ]; then
		k=d
	elif [ -f "$f" ]; then
		if [ -x "$f" ]; then k=x; else k=f; fi
	elif [ -e "$f" ]; then
		k=o
	else
		continue
	fi
	n=$((n + 1))
	if [ "$n" -gt "${GOSSH_MAX:-5000}" ]; then
		printf 'T\0'
		break
	fi
	if [ -w "$f" ]; then w=w; else w=-; fi
	printf '%s%s%s\0' "$k" "$w" "$f"
done
