class Andre < Formula
  desc "Dotfile manager with a terminal interface"
  homepage "https://github.com/lthiagol/andre"
  url "@URL@"
  sha256 "@SHA256@"
  license "MIT"

  depends_on "go" => :build

  def install
    system "go", "build", *std_go_args(ldflags: "-s -w -X main.version=v#{version}"), "./cmd/andre"
  end

  test do
    assert_match "v#{version}", shell_output("#{bin}/andre --version")
  end
end
