# fish completion for tv-screen (Beam: https://github.com/eyadsibai/rimokon)
#
# tv-screen [on] [--extend|--mirror] ... : options alone mean "on", so after one only
# options follow.

# The subcommand, or "-" when options came first, or nothing yet
function __tv_screen_sub
    set -l t (commandline -opc)[2..-1]
    set -q t[1]; or return
    if string match -q -- '-*' $t[1]
        echo -
    else
        echo $t[1]
    end
end

function __tv_screen_at
    contains -- (__tv_screen_sub) $argv
end

# After `headless`, before its on/off/toggle: --mode, --pos and --scale take a value
function __tv_screen_headless_action
    set -l t (commandline -opc)[3..-1]
    while set -q t[1]
        switch $t[1]
            case --mode --pos --scale
                set -q t[2]; or return 1
                set t $t[3..-1]
            case on off toggle
                return 1
            case '*'
                set t $t[2..-1]
        end
    end
end

complete -c tv-screen -f
set -l start 'test -z "$(__tv_screen_sub)"'
# >>> commands: written from the help, by core/internal/cli/completions_test.go
complete -c tv-screen -n $start -a on -d 'Wake the TV and stream to it'
complete -c tv-screen -n $start -a extend -d 'The TV as an extra 4K monitor'
complete -c tv-screen -n $start -a mirror -d 'The TV shows this screen'
complete -c tv-screen -n $start -a off -d 'Stop and put the TV back'
complete -c tv-screen -n $start -a toggle -d 'Off when active, on otherwise'
complete -c tv-screen -n $start -a audio -d 'Audio on the TV or this machine'
complete -c tv-screen -n $start -a headless -d 'Just the virtual TV monitor'
complete -c tv-screen -n $start -a status -d 'Off, extend or mirror'
complete -c tv-screen -n $start -a setup -d 'The one-time setup, guided'
complete -c tv-screen -n $start -a pair -d 'Pair Moonlight: type the TV\'s PIN here'
# <<< commands

set -l streaming "$start; or __tv_screen_at - on extend mirror toggle"
complete -c tv-screen -n $streaming -l extend -d 'The TV as an extra monitor'
complete -c tv-screen -n $streaming -l mirror -d 'The TV shows this screen'
set -l sound "$start; or __tv_screen_at - on extend mirror toggle"
complete -c tv-screen -n $sound -l audio -d 'Sound on the TV'
complete -c tv-screen -n $sound -l no-audio -d 'Sound stays here'
set -l sized "$start; or __tv_screen_at - on extend mirror toggle headless"
complete -c tv-screen -n $sized -l mode -x -a '3840x2160@60 2560x1440@60 1920x1080@60' -d 'WxH@Hz'
complete -c tv-screen -n $sized -l pos -x -d 'Where the TV monitor goes'
complete -c tv-screen -n $sized -l scale -x -d 'The TV monitor scale'
complete -c tv-screen -n '__tv_screen_at audio; and test (count (commandline -opc)) -eq 2' -a 'tv local toggle'
complete -c tv-screen -n '__tv_screen_at headless; and __tv_screen_headless_action' -a 'on off toggle'
complete -c tv-screen -n '__tv_screen_at status' -l json -d 'As JSON'
complete -c tv-screen -n '__tv_screen_at pair' -l web -d "Sunshine's own pairing page"
