{ pkgs }:
let
  inherit (pkgs) lib;
  # Only version-controlled files: never copy local projects, credentials,
  # node_modules or build results to the public package source.
  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.gitTracked ../.;
  };
  manifest = builtins.fromJSON (builtins.readFile ../tools/vscode-iec/package.json);
  version = "0-unstable";
  meta = {
    homepage = "https://github.com/joyautomation/nautilus";
    license = lib.licenses.asl20;
    platforms = lib.platforms.unix;
  };
  npmHashes = {
    hmi = "sha256-23eGyBwoZhr6tmBtZwxoBsl5gyys11Oe1TdiUg5eXZo=";
    hmi-3d = "sha256-zSv8gJEBXQ0pQk9EPQwu7INInHXA3nqbvzoCWJSbogg=";
    webview = "sha256-QdyvvKA+ORtSu7YHsWmSuwFMOaUxiP0gkjPpPlyutCg=";
    extension = "sha256-SxkLW9hyecyKkmHCRJplXU+LWX8qG4QLiWUMBiICQ9E=";
  };
  npmDepsFor = name: directory: pkgs.fetchNpmDeps {
    name = "nautilus-${name}-npm-deps";
    src = lib.fileset.toSource {
      root = ../. + "/${directory}";
      fileset = lib.fileset.unions [
        (../. + "/${directory}/package.json")
        (../. + "/${directory}/package-lock.json")
      ];
    };
    hash = npmHashes.${name};
  };
  hmiDeps = npmDepsFor "hmi" "hmi";
  hmi3dDeps = npmDepsFor "hmi-3d" "hmi-3d";
  webviewDeps = npmDepsFor "webview" "tools/vscode-iec/webview-ui";
in rec {
  naut = pkgs.buildGoModule {
    pname = "nautilus";
    inherit version src;
    vendorHash = "sha256-h8gsxL2uDNnx2MwolD+cgOF1NgExZE6EB7TPaMCVJn4=";
    subPackages = [ "cmd/naut" ];
    env.CGO_ENABLED = 0;
    ldflags = [ "-s" "-w" ];
    # The full suite includes network listeners and subprocess builds; it is
    # available as a separate flake check rather than run during installation.
    doCheck = false;
    meta = meta // {
      description = "SCADA toolkit and IEC 61131-3 compiler";
      mainProgram = "naut";
    };
  };

  vscode-iec-vsix = pkgs.buildNpmPackage {
    pname = "nautilus-vscode-iec-vsix";
    version = manifest.version;
    inherit src;
    nodejs = pkgs.nodejs_22;
    npmRoot = "tools/vscode-iec";
    npmDeps = npmDepsFor "extension" "tools/vscode-iec";
    nativeBuildInputs = [ pkgs.vsce ];

    # Reuse the standard offline npm hook for all four independent lockfiles.
    configurePhase = ''
      runHook preConfigure
      (npmRoot=hmi; npmDeps=${hmiDeps}; npmConfigHook)
      (npmRoot=hmi-3d; npmDeps=${hmi3dDeps}; npmConfigHook)
      (npmRoot=tools/vscode-iec/webview-ui; npmDeps=${webviewDeps}; npmConfigHook)
      # npm pack needs a writable cache after the offline installs.
      export npm_config_cache="$TMPDIR/nautilus-npm-cache"
      runHook postConfigure
    '';
    buildPhase = ''
      runHook preBuild
      npm --prefix hmi run package
      npm --prefix hmi-3d run package
      npm --prefix tools/vscode-iec run vscode:prepublish
      runHook postBuild
    '';
    doCheck = true;
    checkPhase = ''
      runHook preCheck
      npm --prefix tools/vscode-iec test
      runHook postCheck
    '';
    installPhase = ''
      runHook preInstall
      mkdir -p "$out/share"
      cd tools/vscode-iec
      vsce package --no-update-package-json --out "$out/share/vscode-iec.vsix"
      runHook postInstall
    '';
    meta = meta // { description = "nautilus IEC 61131-3 extension VSIX"; };
  };

  vscode-iec = pkgs.vscode-utils.buildVscodeExtension {
    pname = "joyauto-vscode-iec";
    version = manifest.version;
    src = "${vscode-iec-vsix}/share/vscode-iec.vsix";
    vscodeExtPublisher = manifest.publisher;
    vscodeExtName = manifest.name;
    vscodeExtUniqueId = "${manifest.publisher}.${manifest.name}";
    meta = meta // { description = manifest.description; };
  };
}
