class Voodoo < Formula
  desc "Inspect running apps and apply reversible runtime mods"
  homepage "https://github.com/datphalm/Voodoo"
  version "@VERSION@"
  license :cannot_represent

  on_macos do
    on_arm do
      url "https://github.com/datphalm/Voodoo/releases/download/v#{version}/voodoo-darwin-arm64.tar.gz"
      sha256 "@DARWIN_ARM64@"
    end
    on_intel do
      url "https://github.com/datphalm/Voodoo/releases/download/v#{version}/voodoo-darwin-amd64.tar.gz"
      sha256 "@DARWIN_AMD64@"
    end
  end

  on_linux do
    depends_on arch: :x86_64
    url "https://github.com/datphalm/Voodoo/releases/download/v#{version}/voodoo-linux-amd64.tar.gz"
    sha256 "@LINUX_AMD64@"
  end

  def install
    bin.install "voodoo", "voodoo-driver-android", "voodoo-driver-audio",
                "voodoo-driver-fsclip", "voodoo-driver-sysmon",
                "voodoo-driver-native", "voodoo-driver-gfx",
                "voodoo-driver-vm", "voodoo-driver-net"
    doc.install "THIRD_PARTY_NOTICES.txt"
  end

  test do
    assert_match "voodoo #{version}", shell_output("#{bin}/voodoo version")
  end
end
