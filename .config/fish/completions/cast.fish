# fish completion for cast (Beam: https://github.com/eyadsibai/rimokon)
complete -c cast -f
complete -c cast -n __fish_use_subcommand -a play -d 'Replace the queue with these and play'
complete -c cast -n __fish_use_subcommand -a add -d 'Add to the end of the queue'
complete -c cast -n __fish_use_subcommand -a pause -d Pause
complete -c cast -n __fish_use_subcommand -a resume -d Resume
complete -c cast -n __fish_use_subcommand -a toggle -d 'Pause or resume'
complete -c cast -n __fish_use_subcommand -a seek -d 'Jump to a point, or N seconds forward/back'
complete -c cast -n __fish_use_subcommand -a next -d 'Next in the queue'
complete -c cast -n __fish_use_subcommand -a prev -d 'Previous in the queue'
complete -c cast -n __fish_use_subcommand -a jump -d 'Play the nth in the queue'
complete -c cast -n __fish_use_subcommand -a sub-offset -d 'Adjust subtitle timing on the next load'
complete -c cast -n __fish_use_subcommand -a recent -d 'Manage private recent plays'
complete -c cast -n __fish_use_subcommand -a history -d 'Where each video was stopped'
complete -c cast -n __fish_use_subcommand -a restart -d 'Play the current video from the start'
complete -c cast -n __fish_use_subcommand -a remove -d 'Remove the nth from the queue'
complete -c cast -n __fish_use_subcommand -a move -d 'Move the nth to place m'
complete -c cast -n __fish_use_subcommand -a clear -d 'Empty the queue'
complete -c cast -n __fish_use_subcommand -a stop -d 'Stop the TV, keep the queue'
complete -c cast -n __fish_use_subcommand -a status -d "What's playing"
complete -c cast -n __fish_use_subcommand -a resync -d "In a broadcast, every TV to the leader's position"
complete -c cast -n __fish_use_subcommand -a watch -d 'The state as JSON, one line per change'
complete -c cast -n __fish_use_subcommand -a videos -d 'Local videos with saved positions'
complete -c cast -n __fish_use_subcommand -a thumbs -d 'Make missing thumbnails'
complete -c cast -n __fish_use_subcommand -a quit -d 'Stop playback and the background service'

complete -c cast -n '__fish_seen_subcommand_from play add' -F
complete -c cast -n '__fish_seen_subcommand_from play add' -l transcode -d 'Always convert with ffmpeg'
complete -c cast -n '__fish_seen_subcommand_from play add' -l no-subs -d 'Skip subtitles'
complete -c cast -n '__fish_seen_subcommand_from play add' -l audio -d 'Only the sound; desktop is what this computer plays'
complete -c cast -n '__fish_seen_subcommand_from play add' -l from-start -d 'Whatever place is remembered'
complete -c cast -n '__fish_seen_subcommand_from history' -l clear -d 'Forget all places'
complete -c cast -n '__fish_seen_subcommand_from play add' -l stdin -d 'Files and links from stdin, one a line'
complete -c cast -n '__fish_seen_subcommand_from play' -l folder -d 'Then the rest of its folder'
complete -c cast -n '__fish_seen_subcommand_from play add' -l library -d 'Items from a Jellyfin or Plex library'
complete -c cast -n '__fish_seen_subcommand_from play' -l to -x -d 'On these TVs at once (commas between)'
complete -c cast -n '__fish_seen_subcommand_from play' -l all -d 'On every TV at once'
complete -c cast -n '__fish_seen_subcommand_from status' -l json -d 'As JSON'
