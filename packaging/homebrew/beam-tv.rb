# Homebrew formula for Beam's commands. The tap's copy (eyadsibai/homebrew-tap,
# Formula/beam-tv.rb) is this file with the release's url and sha256 filled in;
# .github/workflows/release.yml does that for each tag.
class BeamTv < Formula
  desc "Control LG, Samsung, Android/Google and DLNA TVs and network speakers"
  homepage "https://github.com/eyadsibai/beam-tv"
  url "https://github.com/eyadsibai/beam-tv/archive/refs/tags/v0.0.0.tar.gz"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  license "MIT"
  head "https://github.com/eyadsibai/beam-tv.git", branch: "main"

  # The same programs as the AUR package and the Nix flake; docs/install.md says what each is for
  depends_on "go" => :build
  depends_on "bash"
  depends_on "ffmpeg"
  depends_on "jq"
  depends_on "python@3.13"
  depends_on "yt-dlp"

  def install
    tools = %w[beam cast dlna]
    # The same layout install.sh links: the tools find ../share/beam beside them
    libexec.install ".local"
    bin_dir = libexec/".local/bin"
    # beam needs bash 4+ and cast Python 3.11+; macOS's own are older
    python = Formula["python@3.13"].opt_bin/"python3.13"
    inreplace bin_dir/"beam" do |s|
      s.gsub! "#!/usr/bin/env bash", "#!#{Formula["bash"].opt_bin}/bash"
      s.gsub! "${BEAM_PYTHON:-python3}", "${BEAM_PYTHON:-#{python}}"
    end
    inreplace bin_dir/"cast", "#!/usr/bin/env python3", "#!#{python}"
    # dlna is a small sh script that runs the Go beam-core beside it, and beam runs it for the
    # commands Go has
    cd "core" do
      system "go", "build", *std_go_args(output: bin_dir/"beam-core", ldflags: "-s -w"), "./cmd/beam-core"
    end
    rm bin_dir/"tv-screen" # Linux only (Hyprland, Sunshine)
    tools.each { |t| bin.install_symlink bin_dir/t }

    # Tab completion: bash-completion loads a file per command, so each links to beam's
    completions = libexec/".local/share"
    bash_completion.install completions/"bash-completion/completions/beam"
    (tools - ["beam"]).each { |t| bash_completion.install_symlink bash_completion/"beam" => t }
    zsh_completion.install completions/"zsh/site-functions/_beam"
    fish_completion.install tools.map { |t| ".config/fish/completions/#{t}.fish" }
    rm_r [completions/"bash-completion", completions/"zsh"] # the links left there point at nothing now
    pkgshare.install "examples", "skills"
  end

  def caveats
    <<~EOS
      Find and pair your TVs and speakers:
        beam setup

      When macOS asks about incoming connections, allow beam-core so the TV can
      fetch the file. If you run cast with BEAM_CAST_IMPL=python, allow Python.

      The menu-bar app: brew install --cask eyadsibai/tap/beam

      Let an AI agent drive Beam: in Claude Code, /plugin marketplace add eyadsibai/beam-tv
      then /plugin install beam@beam-tv (or copy #{opt_pkgshare}/skills/beam
      into your agent's skills folder).
    EOS
  end

  test do
    assert_match "beam setup", shell_output("#{bin}/beam help")
    assert_match "cast play", shell_output("#{bin}/cast --help")
    # dlna is the Go beam-core's
    assert_match "dlna seek", shell_output("#{libexec}/.local/bin/beam-core dlna --help")
    assert_match "dlna seek", shell_output("#{bin}/dlna --help")
    # and the Go beam is in it
    assert_match(/^Tools: .*\bbeam\b/, shell_output("#{libexec}/.local/bin/beam-core --help"))
    ENV["HOME"] = testpath
    system bin/"beam", "tvs"
    assert_match "_beam", (bash_completion/"cast").read
    assert_path_exists fish_completion/"beam.fish"
  end
end
