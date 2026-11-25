{ pkgs, packages }:
{
  go = packages.naut.overrideAttrs (old: {
    pname = "nautilus-go-checks";
    goModules = packages.naut.goModules;
    subPackages = [ "." ];
    nativeBuildInputs = (old.nativeBuildInputs or [ ]) ++ [ pkgs.git pkgs.nodejs_22 ];
    buildPhase = ''
      runHook preBuild
      go build ./...
      go vet ./...
      runHook postBuild
    '';
    doCheck = true;
    checkPhase = ''
      runHook preCheck
      go test ./...
      runHook postCheck
    '';
    installPhase = "touch $out";
  });

  packages = pkgs.runCommand "nautilus-package-checks" {
    nativeBuildInputs = [ pkgs.nodejs_22 ];
  } ''
    ${packages.naut}/bin/naut version | grep '^nautilus '
    node ${./test-extension.cjs} ${packages.vscode-iec}/share/vscode/extensions/joyauto.vscode-iec
    touch "$out"
  '';
}
