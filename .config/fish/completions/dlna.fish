# fish completion for dlna (Beam: https://github.com/eyadsibai/beam-tv)
complete -c dlna -f
complete -c dlna -n __fish_use_subcommand -a cast -d 'Serve a video file and play it on the TV'
complete -c dlna -n __fish_use_subcommand -a seek -d 'Jump to a point'
complete -c dlna -n __fish_use_subcommand -a state -d "The TV's player state"
complete -c dlna -n __fish_use_subcommand -a volume -d 'Show or set the volume'
complete -c dlna -n __fish_use_subcommand -a mute -d 'Mute on or off'

# dlna <command> <host> ...: the host comes first, then the file or on/off
function __dlna_after_host -a cmd
    set -l t (commandline -opc)
    test (count $t) -eq 3; and test "$t[2]" = $cmd
end
complete -c dlna -n '__dlna_after_host cast' -F
complete -c dlna -n '__dlna_after_host mute' -a 'on off'
