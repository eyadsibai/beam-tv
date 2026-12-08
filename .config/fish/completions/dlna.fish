# fish completion for dlna (Beam: https://github.com/eyadsibai/beam-tv)
complete -c dlna -f
complete -c dlna -n __fish_use_subcommand -a cast -d 'Serve a video file and play it on the TV'
complete -c dlna -n __fish_use_subcommand -a seek -d 'Jump to a point'
complete -c dlna -n __fish_use_subcommand -a state -d "The TV's player state"
complete -c dlna -n __fish_use_subcommand -a volume -d 'Show or set the volume'
complete -c dlna -n __fish_use_subcommand -a mute -d 'Mute on or off'
complete -c dlna -n '__fish_seen_subcommand_from cast' -F
complete -c dlna -n '__fish_seen_subcommand_from mute' -a 'on off'
