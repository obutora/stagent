package install

// Prompt marks (OSC 133, the FinalTerm marks) of the shell wrappers: A
// where a prompt starts, B where the command line starts, C where the
// command's output starts and D ; <exit code> where it ended. SSH Term
// moves between prompts with them, copies one command's output, and
// stagent notifies a long command's end (notify.command_after_s).
//
// The shell decides at its first prompt, once every startup file ran: a
// terminal of "dumb", iTerm2's shell integration, or a prompt string, a
// prompt hook or (bash, zsh) any function that already holds "133;" (the
// integrations of kitty, Ghostty, WezTerm, VS Code's 133 form, prompt
// themes that mark) leave the shell as it is, and so does fish 4, which
// marks its prompts itself. Otherwise bash and zsh get A and D (with the
// last exit code) at the start of PS1 and B at its end — put back at every
// prompt, last among the prompt hooks, for themes that rebuild PS1 — and
// C in PS0 (bash 4.4 and later; older bash marks no command) or a preexec
// hook (zsh); fish 3 gets A, C and D from its fish_prompt, fish_preexec and
// fish_postexec events, and B after the prompt fish_prompt writes, which
// the wrapper wraps (as it is at the first prompt). A D with no C before it (the first prompt, an
// empty line) marks no command. The scripts spell 133 through a variable,
// so that their own functions do not read as another integration's.

const posixMarks = `# Prompt marks (OSC 133) for SSH Term, left out when the shell marks its
# prompts already.
__stagent_mk=133
if [ -n "${BASH_VERSION:-}" ]; then
  __stagent_marks_last() {
    local c
    case "$(declare -p PROMPT_COMMAND 2>/dev/null)" in
      "declare -a"*)
        local -a k=()
        for c in "${PROMPT_COMMAND[@]}"; do
          [ "$c" = __stagent_marks ] || k+=("$c")
        done
        PROMPT_COMMAND=("${k[@]}" __stagent_marks)
        ;;
      *)
        c=${PROMPT_COMMAND//__stagent_marks/:}
        PROMPT_COMMAND="${c:+$c$'\n'}__stagent_marks"
        ;;
    esac
  }
  __stagent_marks() {
    local s=$? a b
    if [ -z "${__stagent_marks_on:-}" ]; then
      __stagent_marks_on=0
      if [ "${TERM:-dumb}" != dumb ] && [ -z "${ITERM_SHELL_INTEGRATION_INSTALLED:-}" ]; then
        case "$PS1${PS0:-}${PROMPT_COMMAND[*]}$(declare -f)" in
          *"$__stagent_mk;"*) ;;
          *) __stagent_marks_on=1 ;;
        esac
      fi
      __stagent_marks_last
    fi
    if [ "$__stagent_marks_on" = 1 ]; then
      a='\[\e]'$__stagent_mk';D;$?\a\e]'$__stagent_mk';A\a\]'
      b='\[\e]'$__stagent_mk';B\a\]'
      case $PS1 in "$a"*) ;; *) PS1=$a$PS1 ;; esac
      case $PS1 in *"$b") ;; *) PS1=$PS1$b ;; esac
      case ${PS0:-} in *"$__stagent_mk;C"*) ;; *) PS0=${PS0:-}'\e]'$__stagent_mk';C\a' ;; esac
    fi
    return $s
  }
  __stagent_marks_last
elif [ -n "${ZSH_VERSION:-}" ]; then
  __stagent_marks() {
    local a b
    if [[ -z ${__stagent_marks_on:-} ]]; then
      __stagent_marks_on=0
      if [[ ${TERM:-dumb} != dumb && -z ${ITERM_SHELL_INTEGRATION_INSTALLED:-} && -o prompt_percent &&
        "$PS1$RPS1${(j::)precmd_functions}${(j::)preexec_functions}${(j::)${(@v)functions}}" != *"$__stagent_mk;"* ]]; then
        __stagent_marks_on=1
        preexec_functions+=(__stagent_marks_exec)
      fi
      precmd_functions=(${precmd_functions:#__stagent_marks} __stagent_marks)
    fi
    if [[ $__stagent_marks_on = 1 ]]; then
      a=$'%{\e]'$__stagent_mk$';D;%?\a\e]'$__stagent_mk$';A\a%}'
      b=$'%{\e]'$__stagent_mk$';B\a%}'
      [[ $PS1 == "$a"* ]] || PS1=$a$PS1
      [[ $PS1 == *"$b" ]] || PS1=$PS1$b
    fi
  }
  __stagent_marks_exec() { printf '\033]%s;C\007' "$__stagent_mk"; }
  precmd_functions=(${precmd_functions:#__stagent_marks} __stagent_marks)
fi
`

const fishMarks = `# Prompt marks (OSC 133) for SSH Term, left out when the shell marks its
# prompts already (fish 4 does).
set -g __stagent_mk 133
function __stagent_marks_install
    function __stagent_marks_init --on-event fish_prompt
        functions -e __stagent_marks_init
        test "$TERM" != dumb; and not set -q ITERM_SHELL_INTEGRATION_INSTALLED; or return
        set -l hooks fish_prompt (functions --handlers-type generic | string replace -r -f '^fish_(?:prompt|preexec|postexec) ' '' | string match -v '__stagent_*')
        if string match -q -- "*$__stagent_mk;*" (functions $hooks 2>/dev/null)
            return
        end
        function __stagent_marks_prompt --on-event fish_prompt
            printf '\e]%s;A\a' $__stagent_mk
        end
        function __stagent_marks_preexec --on-event fish_preexec
            printf '\e]%s;C\a' $__stagent_mk
        end
        function __stagent_marks_postexec --on-event fish_postexec
            printf '\e]%s;D;%s\a' $__stagent_mk $status
        end
        if functions -q fish_prompt; and functions -c fish_prompt __stagent_marks_shown_prompt
            function fish_prompt
                __stagent_marks_shown_prompt
                printf '\e]%s;B\a' $__stagent_mk
            end
        end
        __stagent_marks_prompt
    end
end
if string match -q -r '^[0-3]\.' -- $FISH_VERSION
    __stagent_marks_install
end
`
