# fish completion for beam (Beam: https://github.com/eyadsibai/rimokon)

# As beam picks it (naming.Path): rimokon's folder, or beam's while the other isn't there or is empty.
# A link by the new name is in use wherever it leads, but for one to itself (settings move makes one).
function __beam_config
    set -l dir $HOME/.config
    if set -q XDG_CONFIG_HOME; and test -n "$XDG_CONFIG_HOME"
        set dir $XDG_CONFIG_HOME
    end
    set -l name rimokon
    set -l new $dir/rimokon
    if test -e $dir/beam; or test -L $dir/beam
        if test -L $new
            test (command readlink $new) = rimokon; and set name beam
        else if not test -e $new
            set name beam
        else if test -d $new; and test -r $new
            set -l files (command ls -A $new 2>/dev/null)
            test (count $files) -eq 0; and set name beam
        end
    end
    echo $dir/$name/config.toml
end

# The TVs and the speakers set up, as beam lists them, from the settings' text: a Tab never runs the config
function __beam_tvs
    command beam --complete tvs 2>/dev/null </dev/null | string replace -r '^\*' '' | string trim | string split -f1 ' '
end

function __beam_speakers
    command beam --complete speakers 2>/dev/null </dev/null | string trim | string split -f1 ' '
end

# The Jellyfin and Plex libraries set up.
function __beam_libraries
    command beam --complete libraries 2>/dev/null </dev/null
end

function __beam_scenes
    for f in (path dirname (__beam_config))/scenes/*
        test -f $f; and path basename $f
    end
end

# The words from the subcommand on, skipping -t/--tv TV and -s/--speaker/--sonos SPEAKER
function __beam_args
    set -l t (commandline -opc)[2..-1]
    while set -q t[1]
        switch $t[1]
            case -t -s --tv --speaker --sonos
                set t $t[3..-1]
            case '-*'
                set t $t[2..-1]
            case '*'
                printf '%s\n' $t
                return 0
        end
    end
    return 1
end

function __beam_needs_command
    not __beam_args >/dev/null
end

# __beam_at CMD [N]: the subcommand is CMD (and N words follow it so far)
function __beam_at -a cmd n
    set -l a (__beam_args)
    test "$a[1]" = $cmd; or return 1
    test -z "$n"; or test (count $a) -eq (math $n + 1)
end

# The command for the TV `beam tv` talks to (by name, prefix or kind; the last -t counts,
# as in beam): __beam_lg, __beam_samsung, __beam_cec or __beam_androidtv (an LG, Samsung, HDMI-CEC
# or Android TV's commands, below), or beam_dlna / beam_chromecast for a TV set up for casting only
function __beam_tv_tool
    set -l t (commandline -opc)[2..-1]
    set -l name
    while set -q t[1]
        switch $t[1]
            case -t --tv
                set -q t[2]; and set name $t[2]
                set t $t[3..-1]
            case '--tv=*'
                set name (string replace -- --tv= '' $t[1])
                set t $t[2..-1]
            case -s --speaker --sonos
                set t $t[3..-1]
            case '--speaker=*' '--sonos=*'
                set t $t[2..-1]
            case '-*'
                set t $t[2..-1]
            case '*'
                break
        end
    end
    set -q name[1]; and set name -t $name
    set -l kind (command beam $name --complete tvs 2>/dev/null </dev/null | string match -rg '^\* \S+ +(\S+)') # the one marked
    switch "$kind"
        case lg ''
            echo __beam_lg
        case samsung
            echo __beam_samsung
        case androidtv
            echo __beam_androidtv
        case roku
            echo __beam_roku
        case dlna
            echo beam_dlna
        case chromecast
            echo beam_chromecast
        case cec
            echo __beam_cec
    end
end

# beam tv ... and beam screen ...: what the TV's own command, or tv-screen, would offer
function __beam_delegate -a tool keep
    # keep: pass the subcommand on too (beam headless ... is tv-screen headless ...)
    set -l a (__beam_args)
    test -n "$keep"; or set a $a[2..-1]
    test -n "$tool"; or return
    if test $tool = beam_dlna # a casting-only TV: what beam's own wrapper takes
        if not set -q a[1]
            printf '%s\n' $__beam_dlna_cmds
        else if test "$a[1]" = cast
            __fish_complete_path (commandline -ct)
        end
        return
    end
    if test $tool = beam_chromecast # a Google Cast device: what beam's own wrapper takes
        if not set -q a[1]
            printf '%s\n' $__beam_chromecast_cmds
        else if test "$a[1]" = cast
            __fish_complete_path (commandline -ct)
        else if contains -- "$a[1]" vol volume; and not set -q a[2]
            printf '%s\n' up down
        end
        return
    end
    # Joined first, and the token quoted: an empty list would make the whole argument vanish
    set -l line (string join ' ' -- $tool (string escape -- $a))
    complete -C "$line $(commandline -ct)"
end

# >>> commands: written from the help, by core/internal/cli/completions_test.go
complete -c beam -n __beam_needs_command -a version -d 'Installed Rimokon version'
complete -c beam -n __beam_needs_command -a demo -d 'Try a simulated TV and speaker'
complete -c beam -n __beam_needs_command -a setup -d 'Find, pair, name and save TVs and speakers'
complete -c beam -n __beam_needs_command -a tvs -d 'The TVs set up'
complete -c beam -n __beam_needs_command -a speakers -d 'The speakers set up'
complete -c beam -n __beam_needs_command -a use -d 'Make this the TV commands go to'
complete -c beam -n __beam_needs_command -a link -d 'Send the TV\'s volume and mute to this speaker'
complete -c beam -n __beam_needs_command -a forget -d 'Remove a TV'
complete -c beam -n __beam_needs_command -a discover -d 'List the TVs and speakers on the network'
complete -c beam -n __beam_needs_command -a adapters -d 'List the HDMI-CEC adapters on this computer'
complete -c beam -n __beam_needs_command -a status -d 'TV power, app and volume'
complete -c beam -n __beam_needs_command -a doctor -d 'Check the setup and say what to fix'
complete -c beam -n __beam_needs_command -a explain -d 'Show the intended target without running a command'
complete -c beam -n __beam_needs_command -a logs -d 'What Rimokon did and why it failed'
complete -c beam -n __beam_needs_command -a on -d 'Turn the TV on'
complete -c beam -n __beam_needs_command -a off -d 'Turn the TV off'
complete -c beam -n __beam_needs_command -a tv -d 'Control the TV'
complete -c beam -n __beam_needs_command -a schedule -d 'Recurring actions (Linux)'
complete -c beam -n __beam_needs_command -a youtube -d 'Play a YouTube video, or search YouTube'
complete -c beam -n __beam_needs_command -a apps -d 'Your favourite apps and which this TV can open'
complete -c beam -n __beam_needs_command -a show -d 'Ask this TV to open a saved show'
complete -c beam -n __beam_needs_command -a shows -d 'Save, list or remove the shows on the remote'
complete -c beam -n __beam_needs_command -a app -d 'Open an app (no name: list them)'
complete -c beam -n __beam_needs_command -a close -d 'Close an app, back to what was on'
complete -c beam -n __beam_needs_command -a input -d 'List the TV\'s inputs, or switch to one'
complete -c beam -n __beam_needs_command -a key -d 'Press remote keys'
complete -c beam -n __beam_needs_command -a notify -d 'A message on the TV'
complete -c beam -n __beam_needs_command -a alert -d 'A message with an OK button'
complete -c beam -n __beam_needs_command -a open -d 'Open a link in the TV\'s browser'
complete -c beam -n __beam_needs_command -a type -d 'Type into the TV\'s keyboard'
complete -c beam -n __beam_needs_command -a gridtype -d 'Type on an app\'s letter grid (Plex, Prime Video, Shahid)'
complete -c beam -n __beam_needs_command -a play -d 'Play'
complete -c beam -n __beam_needs_command -a pause -d 'Pause'
complete -c beam -n __beam_needs_command -a stop -d 'Stop'
complete -c beam -n __beam_needs_command -a ff -d 'Fast forward'
complete -c beam -n __beam_needs_command -a rew -d 'Rewind'
complete -c beam -n __beam_needs_command -a shot -d 'A screenshot of the TV'
complete -c beam -n __beam_needs_command -a peek -d 'Watch the TV\'s screen in a window'
complete -c beam -n __beam_needs_command -a present -d 'Show photos, a PDF or slides on TVs'
complete -c beam -n __beam_needs_command -a test-screen -d 'Show patterns for a visual screen check'
complete -c beam -n __beam_needs_command -a pair -d 'Pair with the TV again'
complete -c beam -n __beam_needs_command -a sonos -d 'Control the Sonos speaker'
complete -c beam -n __beam_needs_command -a speaker -d 'Denon/Marantz IP Control receiver'
complete -c beam -n __beam_needs_command -a vol -d 'Volume: the TV, or its speaker'
complete -c beam -n __beam_needs_command -a mute -d 'Mute'
complete -c beam -n __beam_needs_command -a unmute -d 'Unmute'
complete -c beam -n __beam_needs_command -a remote -d 'A remote in this terminal'
complete -c beam -n __beam_needs_command -a pipe -d 'A live connection for the bar'
complete -c beam -n __beam_needs_command -a message -d 'Show a full-screen message or save a preview'
complete -c beam -n __beam_needs_command -a cast -d 'Play videos on the TV'
complete -c beam -n __beam_needs_command -a move -d 'Go on watching on another TV'
complete -c beam -n __beam_needs_command -a seek -d 'Jump to a point in what\'s cast'
complete -c beam -n __beam_needs_command -a videos -d 'Recent videos, as JSON'
complete -c beam -n __beam_needs_command -a gui -d 'Open the caster window'
complete -c beam -n __beam_needs_command -a library -d 'A Jellyfin or Plex library to cast from'
complete -c beam -n __beam_needs_command -a screen -d 'The TV as a wireless screen'
complete -c beam -n __beam_needs_command -a headless -d 'Just the virtual TV monitor'
complete -c beam -n __beam_needs_command -a devmode -d 'LG Developer Mode'
complete -c beam -n __beam_needs_command -a wait-tv -d 'Wait until the TV answers'
complete -c beam -n __beam_needs_command -a firewall -d 'Let the TV reach this machine'
complete -c beam -n __beam_needs_command -a activity -d 'Start a scene and put settings back later'
complete -c beam -n __beam_needs_command -a scenes -d 'List scenes'
complete -c beam -n __beam_needs_command -a mqtt -d 'Share the TVs with Home Assistant'
complete -c beam -n __beam_needs_command -a mpris -d 'The TV as a media player for media keys'
complete -c beam -n __beam_needs_command -a palette -d 'Search saved rooms, apps and scenes on Linux'
complete -c beam -n __beam_needs_command -a menu -d 'The TV submenu in the Omarchy menu'
complete -c beam -n __beam_needs_command -a web -d 'A remote for phones on your network'
complete -c beam -n __beam_needs_command -a agents -d 'Install the Rimokon skill for AI agents'
complete -c beam -n __beam_needs_command -a mcp -d 'An MCP server, for AI apps to control the TV'
complete -c beam -n __beam_needs_command -a help -d 'Command help and settings'
complete -c beam -n __beam_needs_command -a volume -d 'Alias for vol'
complete -c beam -n __beam_needs_command -a log -d 'Write a log line'
complete -c beam -n __beam_needs_command -a settings -d 'Move the folders to their new name, or convert the former config'
complete -c beam -n '__beam_at library 0' -a add -d 'Set up a Jellyfin or Plex server'
complete -c beam -n '__beam_at library 0' -a discover -d 'Look for DLNA media servers'
complete -c beam -n '__beam_at library 0' -a browse -d 'Browse a DLNA folder'
complete -c beam -n '__beam_at library 0' -a list -d 'The libraries set up'
complete -c beam -n '__beam_at library 0' -a remove -d 'Forget a library'
complete -c beam -n '__beam_at library 0' -a search -d 'Find movies and episodes'
complete -c beam -n '__beam_at library 0' -a recent -d 'What was added last'
complete -c __beam_lg -n __fish_use_subcommand -a status -d 'Power state, app on screen, volume'
complete -c __beam_lg -n __fish_use_subcommand -a on -d 'Turn the TV on (Wake-on-LAN)'
complete -c __beam_lg -n __fish_use_subcommand -a off -d 'Turn the TV off'
complete -c __beam_lg -n __fish_use_subcommand -a screen -d 'Blank the panel, keep the sound (off|on)'
complete -c __beam_lg -n __fish_use_subcommand -a vol -d 'Show or set the volume'
complete -c __beam_lg -n __fish_use_subcommand -a mute -d 'Mute'
complete -c __beam_lg -n __fish_use_subcommand -a unmute -d 'Unmute'
complete -c __beam_lg -n __fish_use_subcommand -a play -d 'Play'
complete -c __beam_lg -n __fish_use_subcommand -a pause -d 'Pause'
complete -c __beam_lg -n __fish_use_subcommand -a stop -d 'Stop'
complete -c __beam_lg -n __fish_use_subcommand -a ff -d 'Fast forward'
complete -c __beam_lg -n __fish_use_subcommand -a rew -d 'Rewind'
complete -c __beam_lg -n __fish_use_subcommand -a input -d 'List inputs, or switch to one'
complete -c __beam_lg -n __fish_use_subcommand -a apps -d 'List installed apps'
complete -c __beam_lg -n __fish_use_subcommand -a app -d 'Launch an app'
complete -c __beam_lg -n __fish_use_subcommand -a close -d 'Close an app'
complete -c __beam_lg -n __fish_use_subcommand -a foreground -d 'The app on screen'
complete -c __beam_lg -n __fish_use_subcommand -a open -d 'Open a URL in the TV browser'
complete -c __beam_lg -n __fish_use_subcommand -a youtube -d 'Play a YouTube video'
complete -c __beam_lg -n __fish_use_subcommand -a ytsearch -d 'Search YouTube'
complete -c __beam_lg -n __fish_use_subcommand -a notify -d 'Show a toast on the TV'
complete -c __beam_lg -n __fish_use_subcommand -a alert -d 'Show a message with an OK button'
complete -c __beam_lg -n __fish_use_subcommand -a shot -d 'Save a screenshot of the TV'
complete -c __beam_lg -n __fish_use_subcommand -a peek -d 'Watch the TV\'s screen in a window'
complete -c __beam_lg -n __fish_use_subcommand -a key -d 'Press remote keys'
complete -c __beam_lg -n __fish_use_subcommand -a type -d 'Type into the TV\'s keyboard'
complete -c __beam_lg -n __fish_use_subcommand -a gridtype -d 'Type on Plex, Prime Video or Shahid\'s letter grid'
complete -c __beam_lg -n __fish_use_subcommand -a remote -d 'Interactive remote in this terminal'
complete -c __beam_lg -n __fish_use_subcommand -a pipe -d 'Drive one connection from stdin'
complete -c __beam_lg -n __fish_use_subcommand -a cast -d 'Play videos on the TV'
complete -c __beam_lg -n __fish_use_subcommand -a devmode -d 'Keep LG Developer Mode alive'
complete -c __beam_lg -n __fish_use_subcommand -a pair -d 'Pair again'
complete -c __beam_lg -n __fish_use_subcommand -a host -d 'The TV\'s address'
complete -c __beam_samsung -n __fish_use_subcommand -a status -d 'Model, power state, volume'
complete -c __beam_samsung -n __fish_use_subcommand -a on -d 'Turn the TV on (Wake-on-LAN)'
complete -c __beam_samsung -n __fish_use_subcommand -a off -d 'Turn the TV off'
complete -c __beam_samsung -n __fish_use_subcommand -a vol -d 'Show or set the volume'
complete -c __beam_samsung -n __fish_use_subcommand -a mute -d 'Mute'
complete -c __beam_samsung -n __fish_use_subcommand -a unmute -d 'Unmute'
complete -c __beam_samsung -n __fish_use_subcommand -a play -d 'Play'
complete -c __beam_samsung -n __fish_use_subcommand -a pause -d 'Pause'
complete -c __beam_samsung -n __fish_use_subcommand -a stop -d 'Stop'
complete -c __beam_samsung -n __fish_use_subcommand -a ff -d 'Fast forward'
complete -c __beam_samsung -n __fish_use_subcommand -a rew -d 'Rewind'
complete -c __beam_samsung -n __fish_use_subcommand -a input -d 'Source menu, or HDMI N'
complete -c __beam_samsung -n __fish_use_subcommand -a apps -d 'List apps'
complete -c __beam_samsung -n __fish_use_subcommand -a app -d 'Launch an app'
complete -c __beam_samsung -n __fish_use_subcommand -a open -d 'Open a URL in the TV browser'
complete -c __beam_samsung -n __fish_use_subcommand -a youtube -d 'Play a YouTube video'
complete -c __beam_samsung -n __fish_use_subcommand -a key -d 'Press remote keys'
complete -c __beam_samsung -n __fish_use_subcommand -a remote -d 'Interactive remote in this terminal'
complete -c __beam_samsung -n __fish_use_subcommand -a cast -d 'Play videos on the TV'
complete -c __beam_samsung -n __fish_use_subcommand -a pair -d 'Pair with a TV'
complete -c __beam_samsung -n __fish_use_subcommand -a find -d 'Look for TVs on the network'
complete -c __beam_samsung -n __fish_use_subcommand -a host -d 'The TV\'s address'
complete -c __beam_androidtv -n __fish_use_subcommand -a pair -d 'Pair; type the code the TV shows'
complete -c __beam_androidtv -n __fish_use_subcommand -a status -d 'Power state, app on screen, volume'
complete -c __beam_androidtv -n __fish_use_subcommand -a on -d 'Turn the TV on'
complete -c __beam_androidtv -n __fish_use_subcommand -a off -d 'Standby'
complete -c __beam_androidtv -n __fish_use_subcommand -a vol -d 'Show or set the volume'
complete -c __beam_androidtv -n __fish_use_subcommand -a mute -d 'Mute'
complete -c __beam_androidtv -n __fish_use_subcommand -a unmute -d 'Unmute'
complete -c __beam_androidtv -n __fish_use_subcommand -a play -d 'Play'
complete -c __beam_androidtv -n __fish_use_subcommand -a pause -d 'Pause'
complete -c __beam_androidtv -n __fish_use_subcommand -a stop -d 'Stop'
complete -c __beam_androidtv -n __fish_use_subcommand -a ff -d 'Fast forward'
complete -c __beam_androidtv -n __fish_use_subcommand -a rew -d 'Rewind'
complete -c __beam_androidtv -n __fish_use_subcommand -a next -d 'Next'
complete -c __beam_androidtv -n __fish_use_subcommand -a prev -d 'Previous'
complete -c __beam_androidtv -n __fish_use_subcommand -a input -d 'Input menu, or HDMI N'
complete -c __beam_androidtv -n __fish_use_subcommand -a apps -d 'Apps known by name'
complete -c __beam_androidtv -n __fish_use_subcommand -a app -d 'Launch an app or open a link'
complete -c __beam_androidtv -n __fish_use_subcommand -a foreground -d 'The app on screen'
complete -c __beam_androidtv -n __fish_use_subcommand -a open -d 'Open a link on the TV'
complete -c __beam_androidtv -n __fish_use_subcommand -a youtube -d 'Play a YouTube video'
complete -c __beam_androidtv -n __fish_use_subcommand -a ytsearch -d 'Search YouTube'
complete -c __beam_androidtv -n __fish_use_subcommand -a key -d 'Press remote keys'
complete -c __beam_androidtv -n __fish_use_subcommand -a type -d 'Type into the text field on screen'
complete -c __beam_androidtv -n __fish_use_subcommand -a remote -d 'Interactive remote in this terminal'
complete -c __beam_androidtv -n __fish_use_subcommand -a pipe -d 'Drive one connection from stdin'
complete -c __beam_androidtv -n __fish_use_subcommand -a cast -d 'Play videos on the TV'
complete -c __beam_androidtv -n __fish_use_subcommand -a host -d 'The TV\'s address'
complete -c __beam_androidtv -n __fish_use_subcommand -a adb -d 'Network debugging (ADB): set up, check, stop'
complete -c __beam_androidtv -n __fish_use_subcommand -a shot -d 'Save a screenshot of the TV (ADB)'
complete -c __beam_androidtv -n __fish_use_subcommand -a peek -d 'Watch the TV\'s screen in a window (ADB)'
complete -c __beam_androidtv -n __fish_use_subcommand -a playing -d 'What\'s playing and where (ADB)'
complete -c __beam_androidtv -n __fish_use_subcommand -a seek -d 'Jump in what\'s playing (ADB)'
complete -c __beam_androidtv -n __fish_use_subcommand -a close -d 'Stop an app (ADB)'
complete -c __beam_androidtv -n __fish_use_subcommand -a moonlight -d 'Open Moonlight (rimokon screen uses it)'
complete -c __beam_cec -n __fish_use_subcommand -a status -d 'Power state and volume'
complete -c __beam_cec -n __fish_use_subcommand -a on -d 'Turn the TV on'
complete -c __beam_cec -n __fish_use_subcommand -a off -d 'Standby'
complete -c __beam_cec -n __fish_use_subcommand -a input -d 'Switch the TV to this computer'
complete -c __beam_cec -n __fish_use_subcommand -a vol -d 'Show or set the volume'
complete -c __beam_cec -n __fish_use_subcommand -a mute -d 'Mute'
complete -c __beam_cec -n __fish_use_subcommand -a unmute -d 'Unmute'
complete -c __beam_cec -n __fish_use_subcommand -a play -d 'Play'
complete -c __beam_cec -n __fish_use_subcommand -a pause -d 'Pause'
complete -c __beam_cec -n __fish_use_subcommand -a stop -d 'Stop'
complete -c __beam_cec -n __fish_use_subcommand -a ff -d 'Fast forward'
complete -c __beam_cec -n __fish_use_subcommand -a rew -d 'Rewind'
complete -c __beam_cec -n __fish_use_subcommand -a next -d 'Next'
complete -c __beam_cec -n __fish_use_subcommand -a prev -d 'Previous'
complete -c __beam_cec -n __fish_use_subcommand -a key -d 'Press remote keys'
complete -c __beam_cec -n __fish_use_subcommand -a remote -d 'Interactive remote in this terminal'
complete -c __beam_cec -n __fish_use_subcommand -a pipe -d 'Drive one connection from stdin'
complete -c __beam_cec -n __fish_use_subcommand -a find -d 'List the CEC adapters on this computer'
complete -c __beam_cec -n __fish_use_subcommand -a host -d 'The TV\'s adapter'
complete -c __beam_roku -n __fish_use_subcommand -a 'find status host on off vol mute unmute play pause ff rew input apps app youtube key type remote pipe'
set -g __beam_cast_cmds play add pause resume toggle seek sub-offset recent history next prev jump restart remove move clear stop resync status quit
set -g __beam_dlna_cmds status host vol volume mute unmute cast
set -g __beam_chromecast_cmds status host on vol volume mute unmute play pause stop youtube cast
# <<< commands

# An LG TV's commands (beam tv <command>) have no separate program with completions to borrow.
complete -c __beam_lg -f
complete -c __beam_lg -n '__fish_seen_subcommand_from notify' -l stdin -d 'Read the message on stdin'
complete -c __beam_lg -n '__fish_seen_subcommand_from alert' -l stdin -d 'Read the message on stdin'
complete -c __beam_lg -n '__fish_seen_subcommand_from alert' -l for -r -d 'Close after a duration'

complete -c __beam_lg -n '__fish_seen_subcommand_from key' -a 'UP DOWN LEFT RIGHT ENTER BACK HOME EXIT MENU INFO VOLUMEUP VOLUMEDOWN MUTE CHANNELUP CHANNELDOWN RED GREEN YELLOW BLUE'
complete -c __beam_lg -n '__fish_seen_subcommand_from vol' -a 'up down'
complete -c __beam_lg -n '__fish_seen_subcommand_from cast' -F
complete -c __beam_lg -n '__fish_seen_subcommand_from screen' -a 'off on'
complete -c __beam_lg -n '__fish_seen_subcommand_from type' -l enter -d 'Press Enter after typing'
complete -c __beam_lg -n 'test (count (commandline -opc)) -eq 2; and __fish_seen_subcommand_from gridtype' -l replace -d 'Clear the search box first'
complete -c __beam_lg -n '__fish_seen_subcommand_from devmode; and not __fish_seen_subcommand_from install' -a 'renew status fetch set gui install'
complete -c __beam_lg -n '__fish_seen_subcommand_from devmode; and __fish_seen_subcommand_from install' -a moonlight
complete -c __beam_lg -n '__fish_seen_subcommand_from shot' -F
complete -c __beam_lg -n '__fish_seen_subcommand_from open youtube ytsearch' -l stdin -d 'Read it from stdin'
complete -c __beam_lg -n '__fish_seen_subcommand_from ytsearch' -l on-tv -d 'Show the results on the TV'

# A Samsung TV's, the same way
complete -c __beam_samsung -f

complete -c __beam_samsung -n '__fish_seen_subcommand_from key' -a 'UP DOWN LEFT RIGHT ENTER RETURN HOME EXIT MENU INFO SOURCE VOLUP VOLDOWN MUTE CHUP CHDOWN PLAY PAUSE STOP FF REWIND POWER RED GREEN YELLOW CYAN'
complete -c __beam_samsung -n '__fish_seen_subcommand_from vol' -a 'up down'
complete -c __beam_samsung -n '__fish_seen_subcommand_from cast' -F
complete -c __beam_samsung -n '__fish_seen_subcommand_from open youtube' -l stdin -d 'Read it from stdin'

# The same for a TV over HDMI-CEC
complete -c __beam_cec -f

complete -c __beam_cec -n '__fish_seen_subcommand_from key' -a 'UP DOWN LEFT RIGHT ENTER BACK HOME MENU INFO INPUT POWER VOLUMEUP VOLUMEDOWN MUTE PLAY PAUSE PLAYPAUSE STOP FF REW NEXT PREV CHANNELUP CHANNELDOWN GUIDE RED GREEN YELLOW BLUE'
complete -c __beam_cec -n '__fish_seen_subcommand_from vol' -a 'up down'
complete -c __beam_cec -n '__fish_seen_subcommand_from find' -l json -d 'As JSON'

# Roku ECP, selected through beam tv (there is no separate executable).
complete -c __beam_roku -f
complete -c __beam_roku -n '__fish_seen_subcommand_from key' -a 'UP DOWN LEFT RIGHT OK ENTER SELECT BACK HOME INFO SEARCH BACKSPACE InstantReplay VOLUMEUP VOLUMEDOWN MUTE PLAY FF REW POWERON POWEROFF CHANNELUP CHANNELDOWN InputTuner InputAV1 InputHDMI1 InputHDMI2 InputHDMI3 InputHDMI4'
complete -c __beam_roku -n '__fish_seen_subcommand_from vol' -a 'up down'
complete -c __beam_roku -n '__fish_seen_subcommand_from input' -a '1 2 3 4 tuner av'
complete -c __beam_roku -n '__fish_seen_subcommand_from find apps' -l json -d 'JSON output'
complete -c __beam_roku -n '__fish_seen_subcommand_from type' -l enter -d 'Press Enter after typing'
complete -c __beam_roku -n '__fish_seen_subcommand_from type youtube' -l stdin -d 'Read it from stdin'

# An Android TV's, the same way
complete -c __beam_androidtv -f

complete -c __beam_androidtv -n '__fish_seen_subcommand_from key' -a 'UP DOWN LEFT RIGHT ENTER BACK HOME MENU INFO SEARCH SETTINGS GUIDE INPUT POWER VOLUMEUP VOLUMEDOWN MUTE PLAY PAUSE PLAYPAUSE STOP FF REW NEXT PREV CHANNELUP CHANNELDOWN RED GREEN YELLOW BLUE'
complete -c __beam_androidtv -n '__fish_seen_subcommand_from vol' -a 'up down'
complete -c __beam_androidtv -n '__fish_seen_subcommand_from cast' -F
complete -c __beam_androidtv -n '__fish_seen_subcommand_from type' -l enter -d 'Press Enter after typing'
complete -c __beam_androidtv -n '__fish_seen_subcommand_from open youtube ytsearch' -l stdin -d 'Read it from stdin'
complete -c __beam_androidtv -n '__fish_seen_subcommand_from type' -l adb -d 'Type as key presses over ADB'
complete -c __beam_androidtv -n '__fish_seen_subcommand_from adb' -a 'status setup pair connect off'
complete -c __beam_androidtv -n '__fish_seen_subcommand_from apps playing' -l json -d 'As JSON'
complete -c __beam_androidtv -n '__fish_seen_subcommand_from shot' -F

# __beam_sleep_args: at beam tv off, or its --in, on a TV beam can turn off
function __beam_sleep_args
    set -l a (__beam_args)
    test "$a[1]" = tv; and test "$a[2]" = off; and test (count $a) -le 3; or return 1
    not contains -- (__beam_tv_tool) beam_dlna beam_chromecast
end

# beam cast <one of those> ...: the command wins even over a file of that name (./name plays it)
function __beam_cast_sub
    set -l a (__beam_args)
    test "$a[1]" = cast; and set -q a[2]; and contains -- $a[2] $__beam_cast_cmds
end

complete -c beam -f
complete -c beam -n __beam_needs_command -s t -l tv -x -a '(__beam_tvs)' -d 'The TV for this command'
complete -c beam -n __beam_needs_command -s s -l speaker -x -a '(__beam_speakers)' -d 'The speaker for this command'
complete -c beam -n __beam_needs_command -l sonos -x -a '(__beam_speakers)' -d 'The speaker for this command (older name)'

complete -c beam -n '__beam_at help 0' -a '(command beam --complete help 2>/dev/null </dev/null)'
complete -c beam -n __beam_needs_command -l version -d 'Installed Rimokon version'
complete -c beam -n '__beam_at logs' -a '-f -n --component --level --bundle --keep-ips --debug-on --debug-off --path'
complete -c beam -n '__beam_at explain 0' -l json -d 'Print the plan as JSON'
complete -c beam -n '__beam_at speaker 0' -a 'power input mode'
complete -c beam -n '__beam_at move' -l off -d 'Turn the first TV off then'
complete -c beam -n '__beam_at demo' -l help
complete -c beam -n '__beam_at test-screen' -l panel-care -d 'Open LG TV settings'
complete -c beam -n '__beam_at present 0' -x -a 'next prev stop status (__beam_tvs)'
complete -c beam -n '__beam_at present 1' -F
complete -c beam -n '__beam_at message' -l for -x -d 'Duration from 5s to 10m'
complete -c beam -n '__beam_at message' -l clear -d 'End this message early'
complete -c beam -n '__beam_at message' -l over -d 'Pause and resume a single film'
complete -c beam -n '__beam_at message' -l save -r -F -d 'Save the PNG'
complete -c beam -n '__beam_at message' -l size -r -a 'small medium large'
complete -c beam -n '__beam_at message' -l font -r -F -a rounded
complete -c beam -n '__beam_at message' -l color -r -d 'Text colour (#RRGGBB)'
complete -c beam -n '__beam_at message' -l background -r -d 'Background colour (#RRGGBB)'
complete -c beam -n '__beam_at message' -l stdin -d 'Read message text from stdin'
complete -c beam -n '__beam_at activity 0' -a 'status stop forget (__beam_scenes)'
complete -c beam -n '__beam_at activity 1' -l plan -d 'Review without sending'
complete -c beam -n '__beam_at activity 1' -l keep -d 'Keep the room as it is'
complete -c beam -n '__beam_at mqtt 0' -a 'review install remove withdraw'
complete -c beam -n '__beam_at shows 0' -a 'add remove'
complete -c beam -n '__beam_at shows; and test (__beam_args)[2] = add; and test (count (__beam_args)) -ge 3' -l kind -x -a 'movie series episode' -d 'Title kind on Netflix, or movie on Disney+'

complete -c beam -n '__beam_at agents 0' -a 'install status remove'
complete -c beam -n '__beam_at agents; and contains -- (__beam_args)[2] install remove' -a 'claude codex gemini opencode shared claude-desktop cursor vscode'
complete -c beam -n __beam_needs_command -a '(__beam_scenes)' -d Scene

complete -c beam -n '__beam_at schedule 0' -a 'add list disable remove'
complete -c beam -n '__beam_at schedule 1; and contains add (commandline -opc)' -a 'daily weekdays weekends'
complete -c beam -n '__beam_at schedule; and contains list (commandline -opc)' -l json -d 'As JSON'
complete -c beam -n '__beam_at use 0; or __beam_at forget 0' -a '(__beam_tvs)'
complete -c beam -n '__beam_at link 0' -a '(__beam_speakers) none'
complete -c beam -n '__beam_at discover; or __beam_at adapters; or __beam_at doctor; or __beam_at status' -l json -d 'As JSON'
complete -c beam -n '__beam_at status' -l all -d 'Every configured TV and speaker'
complete -c beam -n '__beam_at apps' -l json -d 'As JSON'
complete -c beam -n '__beam_at apps' -l refresh -d 'Ask the TV again'
complete -c beam -n '__beam_at apps' -l all -d 'Every app installed on the TV'
complete -c beam -n '__beam_at vol 0' -a 'up down'
complete -c beam -n '__beam_at headless' -a '(__beam_delegate tv-screen keep)'
# beam app, close, input, key, notify, alert, open, type, gridtype: as beam tv <command>
complete -c beam -n '__beam_at app; or __beam_at close; or __beam_at input; or __beam_at key; or __beam_at notify; or __beam_at alert; or __beam_at open; or __beam_at type; or __beam_at gridtype' -a '(__beam_delegate (__beam_tv_tool) keep)'
complete -c beam -n '__beam_at shot 0' -F -a '-' -d 'A PNG to stdout'
complete -c beam -n '__beam_at devmode 0' -a 'renew status fetch set gui install'
complete -c beam -n '__beam_at devmode 1; and __fish_seen_subcommand_from install' -a moonlight
complete -c beam -n '__beam_at setup' -l yes -d 'Accept the LG renewal timer offer'
complete -c beam -n '__beam_at firewall 0' -a remove
complete -c beam -n '__beam_at menu 0' -a 'install remove'
complete -c beam -n '__beam_at web' -l port -x -d 'Port to listen on'
complete -c beam -n '__beam_at web' -l host -x -d 'Address to listen on'
complete -c beam -n '__beam_at web' -l new-token -d 'A new link; phones open it again'
complete -c beam -n '__beam_at web' -l guest -d "A link for a guest: one TV, for a time"
complete -c beam -n '__beam_at web' -l tv -x -a '(__beam_tvs)' -d "The guest's TV"
complete -c beam -n '__beam_at web' -l expires -x -d "When the guest's link ends: 3h, 90m"
complete -c beam -n '__beam_at web' -l max-vol -x -d "How loud a guest may go, 0 to 100"
complete -c beam -n '__beam_at web' -l guest-list -d "The guest links there are"
complete -c beam -n '__beam_at web' -l guest-revoke -x -d "End a guest link, by its ID"
complete -c beam -n '__beam_at mcp' -l help -d 'What it does and how to add it'
complete -c beam -n '__beam_at youtube 0' -a search -d 'Search YouTube (--on-tv: on the TV)'
complete -c beam -n '__beam_at youtube 0' -l stdin -d 'The link from stdin'
complete -c beam -n '__beam_at youtube; and contains -- (__beam_args)[2] search' -l on-tv -d 'Show the results on the TV (LG)'
complete -c beam -n '__beam_at youtube; and contains -- (__beam_args)[2] search' -l stdin -d 'The search from stdin'
complete -c beam -n '__beam_at cast 0' -a "$__beam_cast_cmds" -d 'Queue command'
complete -c beam -n '__beam_at remote 0; or __beam_at cast 0' -l window -d 'In a window of its own (Linux, with Quickshell)'
complete -c beam -n '__beam_at remote 1; or __beam_at cast 1; and contains -- (__beam_args)[2] --window' -l toggle -d 'Close it when it is open'
complete -c beam -n '__beam_at remote 1; or __beam_at cast 1; and contains -- (__beam_args)[2] --window' -l check -d 'Say whether it can open here'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -F
complete -c beam -n '__beam_at cast 0' -l plan -d 'Preview media and targets offline'
complete -c beam -n '__beam_at cast; and contains -- --plan (__beam_args); and not contains -- --window (__beam_args)' -l json -d 'Print the plan as JSON'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l transcode -d 'Always convert with ffmpeg'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l no-subs -d 'No subtitles'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l audio -d 'Only the sound; desktop is what this computer plays'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l from-start -d 'Whatever place is remembered'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l folder -d 'Then the rest of its folder'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l stdin -d 'Files and links from stdin, one a line'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l library -d 'Items from a Jellyfin or Plex library'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l to -x -a '(__beam_tvs)' -d 'On these TVs at once (commas between)'
complete -c beam -n '__beam_at cast; and not __beam_cast_sub; and not contains -- --window (__beam_args)' -l all -d 'On every TV at once'
complete -c beam -n '__beam_at settings 0' -a migrate -d 'Convert the former config'
complete -c beam -n '__beam_at settings 0' -a move -d 'Give the folders their new name'
complete -c beam -n '__beam_at settings; and contains -- (__beam_args)[2] migrate' -l print -d 'Print the conversion without writing'
complete -c beam -n '__beam_at library 1; and contains -- (__beam_args)[2] discover' -a dlna
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] browse' -l container -x
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] browse' -l offset -x
complete -c beam -n '__beam_at library 1; and contains -- (__beam_args)[2] add' -a 'jellyfin plex dlna'
complete -c beam -n '__beam_at library 1; and contains -- (__beam_args)[2] remove' -a '(__beam_libraries)'
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] add' -l name -x -d 'Name it'
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] add; and contains -- jellyfin (__beam_args)[3]' -l user -x -d 'Jellyfin user'
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] add; and contains -- jellyfin (__beam_args)[3]' -l api-key -d 'Paste a Jellyfin API key'
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] list search recent browse discover' -l json -d 'As JSON'
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] search recent browse' -l library -x -a '(__beam_libraries)' -d 'Just this library'
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] search recent browse' -l limit -x -d 'At most N'
complete -c beam -n '__beam_at library; and contains -- (__beam_args)[2] search' -l stdin -d 'The query from stdin'
complete -c beam -n __beam_cast_sub -a '(__beam_delegate cast)'
complete -c beam -n '__beam_at tv; and not __beam_sleep_args' -a '(__beam_delegate (__beam_tv_tool))'
# beam tv off --in <time> | --cancel: the sleep timer
complete -c beam -n '__beam_sleep_args' -l in -x -a '15m 30m 45m 1h 1h30m 2h' -d 'Turn the TV off after this long'
complete -c beam -n '__beam_sleep_args' -l cancel -d "Stop the TV's sleep timer"
complete -c beam -n '__beam_at screen' -a '(__beam_delegate tv-screen)'

# Both public command names share the same completion rules.
complete -c rimokon -w beam
