with import <nixpkgs> {}; stdenv.mkDerivation rec {
  pname = "computer-use-overlay";
  version = "0.4.3";
  src = ./.;

  nativeBuildInputs = [ pkg-config wayland-scanner ];
  buildInputs = [ wayland wayland-protocols wlr-protocols cairo pango nlohmann_json ];

  makeFlags = [
    "WAYLAND_SCANNER=${wayland-scanner.bin}/bin/wayland-scanner"
    "WLR_PROTOCOLS_DIR=${wlr-protocols}/share/wlr-protocols"
    "WP_PROTOCOLS_DIR=${wayland-protocols}/share/wayland-protocols"
  ];

  installPhase = ''
    runHook preInstall
    install -Dm755 computer-use-overlay "$out/bin/computer-use-overlay"
    runHook postInstall
  '';

  meta = {
    description = "Computer Use indicator overlay for Hyprland/Wayland";
    platforms = lib.platforms.linux;
  };
}
