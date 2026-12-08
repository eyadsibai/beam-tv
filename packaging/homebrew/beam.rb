# Homebrew cask for Beam's menu-bar app. The tap's copy (eyadsibai/homebrew-tap,
# Casks/beam.rb) gets the release's version and sha256 from release.yml.
cask "beam" do
  version "0.0.0"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"

  url "https://github.com/eyadsibai/beam-tv/releases/download/v#{version}/Beam-macOS.zip"
  name "Beam"
  desc "Menu-bar remote for LG, Samsung, Android/Google and DLNA TVs and Sonos"
  homepage "https://github.com/eyadsibai/beam-tv"

  depends_on formula: "eyadsibai/tap/beam-tv"
  depends_on macos: ">= :ventura"

  app "Beam.app"

  # Built and ad-hoc signed by the release workflow, not notarized
  postflight do
    system_command "/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", "#{appdir}/Beam.app"]
  end

  uninstall quit: "tv.beam.Beam"

  zap trash: "~/Library/Preferences/tv.beam.Beam.plist"
end
