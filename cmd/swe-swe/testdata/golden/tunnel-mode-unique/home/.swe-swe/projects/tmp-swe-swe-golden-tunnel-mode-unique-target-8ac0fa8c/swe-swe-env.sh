# /etc/profile.d/zz-swe-swe-env.sh -- load $PWD/.swe-swe/env into login shells.
#
# Login shells (e.g. the "Terminal" tab, which runs `bash -l`) source
# /etc/profile, which resets PATH and drops whatever swe-swe-server injected
# from .swe-swe/env. Re-applying the file here (the `zz-` prefix sorts it last
# in /etc/profile.d/) lets user values survive.
#
# The file is READ AS DATA, never sourced as shell code. This mirrors
# swe-swe-server's parseEnvLines (swe-swe-server/main.go) so the terminal and
# the agent see identical values:
#   - each line is trimmed; blank lines and #-comments are skipped
#   - KEY=VALUE splits on the first `=`; VALUE is literal (quotes, spaces,
#     `&`, `;` and backticks are kept as-is, nothing is executed)
#   - $NAME and ${NAME} in VALUE expand against earlier lines, then the env
#     (unset -> empty), with the same edge cases as Go's os.Expand
# Lines whose KEY is not a valid shell identifier are skipped.
#
# POSIX sh only: /etc/profile may be sourced by shells other than bash.
# Helper names are prefixed and unset at the end so nothing leaks into the
# user's shell.

__swe_env_expand() {
    __swe_rest=$1
    __swe_out=
    while :; do
        case $__swe_rest in
            *'$'*) ;;
            *) break ;;
        esac
        __swe_out=$__swe_out${__swe_rest%%\$*}
        __swe_rest=${__swe_rest#*\$}
        case $__swe_rest in
            '{'*'}'*)
                # ${...}: Go looks up the raw text between the braces; a
                # non-identifier (e.g. ${A:-b}) can never be set, so -> empty.
                __swe_name=${__swe_rest#\{}
                __swe_name=${__swe_name%%\}*}
                __swe_rest=${__swe_rest#*\}}
                case $__swe_name in
                    '' | [0-9]* | *[!A-Za-z0-9_]*) continue ;;
                esac
                ;;
            [A-Za-z_]*)
                __swe_tail=${__swe_rest#?}
                __swe_name=${__swe_rest%"$__swe_tail"}
                while :; do
                    case $__swe_tail in
                        [A-Za-z0-9_]*)
                            __swe_c=${__swe_tail#?}
                            __swe_name=$__swe_name${__swe_tail%"$__swe_c"}
                            __swe_tail=$__swe_c
                            ;;
                        *) break ;;
                    esac
                done
                __swe_rest=$__swe_tail
                ;;
            [0-9]* | [*#@!?-]* | \$*)
                # Go treats $1, $$, $? ... as one-char names that are never
                # set in the env -> they expand to empty.
                __swe_rest=${__swe_rest#?}
                continue
                ;;
            '{'*)
                # Unclosed `${`: Go drops the two characters.
                __swe_rest=${__swe_rest#?}
                continue
                ;;
            *)
                # `$` not followed by a name (end of value, space, `/`...):
                # Go keeps the `$` literally.
                __swe_out=$__swe_out'$'
                continue
                ;;
        esac
        # Safe: __swe_name is validated as an identifier above.
        eval "__swe_out=\$__swe_out\${$__swe_name-}"
    done
    __swe_out=$__swe_out$__swe_rest
}

if [ -f "$PWD/.swe-swe/env" ]; then
    while IFS= read -r __swe_line || [ -n "$__swe_line" ]; do
        # trim leading/trailing whitespace
        __swe_line=${__swe_line#"${__swe_line%%[![:space:]]*}"}
        __swe_line=${__swe_line%"${__swe_line##*[![:space:]]}"}
        case $__swe_line in
            '' | '#'*) continue ;;
            *=*) ;;
            *) continue ;;
        esac
        __swe_key=${__swe_line%%=*}
        case $__swe_key in
            '' | [0-9]* | *[!A-Za-z0-9_]*) continue ;;
        esac
        __swe_env_expand "${__swe_line#*=}"
        export "$__swe_key=$__swe_out"
    done < "$PWD/.swe-swe/env"
fi

unset __swe_line __swe_key __swe_out __swe_rest __swe_name __swe_tail __swe_c
unset -f __swe_env_expand
