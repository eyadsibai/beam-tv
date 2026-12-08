# fish completion for tv-screen (Beam: https://github.com/eyadsibai/beam-tv)
complete -c tv-screen -f
complete -c tv-screen -n __fish_use_subcommand -a on -d 'Wake the TV and stream to it'
complete -c tv-screen -n __fish_use_subcommand -a extend -d 'The TV as an extra 4K monitor'
complete -c tv-screen -n __fish_use_subcommand -a mirror -d 'The TV shows this screen'
complete -c tv-screen -n __fish_use_subcommand -a off -d 'Stop and put the TV back'
complete -c tv-screen -n __fish_use_subcommand -a toggle -d 'Off when active, on otherwise'
complete -c tv-screen -n __fish_use_subcommand -a audio -d 'Audio on the TV or this machine'
complete -c tv-screen -n __fish_use_subcommand -a headless -d 'Just the virtual TV monitor'
complete -c tv-screen -n __fish_use_subcommand -a status -d 'Off, extend or mirror'
complete -c tv-screen -n __fish_use_subcommand -a pair -d "Open Sunshine's pairing page"

set -l streaming '__fish_use_subcommand; or __fish_seen_subcommand_from on extend mirror toggle'
complete -c tv-screen -n $streaming -l extend -d 'The TV as an extra monitor'
complete -c tv-screen -n $streaming -l mirror -d 'The TV shows this screen'
complete -c tv-screen -n $streaming -l audio -d 'Sound on the TV'
complete -c tv-screen -n $streaming -l no-audio -d 'Sound stays here'
set -l sized '__fish_use_subcommand; or __fish_seen_subcommand_from on extend mirror headless'
complete -c tv-screen -n $sized -l mode -x -a '3840x2160@60 2560x1440@60 1920x1080@60' -d 'WxH@Hz'
complete -c tv-screen -n $sized -l pos -x -d 'Where the TV monitor goes'
complete -c tv-screen -n $sized -l scale -x -d 'The TV monitor scale'
complete -c tv-screen -n '__fish_seen_subcommand_from audio' -a 'tv local toggle'
complete -c tv-screen -n '__fish_seen_subcommand_from headless' -a 'on off toggle'
complete -c tv-screen -n '__fish_seen_subcommand_from status' -l json -d 'As JSON'
