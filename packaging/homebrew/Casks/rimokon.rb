# Homebrew cask for Beam's menu-bar app. The tap's copy (eyadsibai/homebrew-tap,
# Casks/rimokon.rb) gets the release's version and sha256 from release.yml.
cask "rimokon" do
  version "0.0.0"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"

  url "https://github.com/eyadsibai/rimokon/releases/download/v#{version}/Rimokon-macOS.zip"
  name "Rimokon"
  desc "Menu-bar remote for LG, Samsung, Android/Google and DLNA TVs and Sonos"
  homepage "https://github.com/eyadsibai/rimokon"

  conflicts_with cask: "eyadsibai/tap/beam"
  depends_on formula: "eyadsibai/tap/rimokon"
  depends_on macos: :ventura # or newer

  app "Rimokon.app"

  # Built and ad-hoc signed by the release workflow, not notarized
  postflight do
    system_command "/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", "#{appdir}/Rimokon.app"]
  end

  uninstall quit: "tv.beam.Beam"

  zap trash: "~/Library/Preferences/tv.beam.Beam.plist"
end
