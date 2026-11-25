{
  description = "nautilus SCADA CLI and IEC 61131-3 VS Code extension";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
      packagesFor = pkgs: import ./nix/packages.nix { inherit pkgs; };
    in {
      packages = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          packages = packagesFor pkgs;
          editorPkgs = import nixpkgs {
            inherit system;
            config.allowUnfreePredicate = pkg: nixpkgs.lib.getName pkg == "vscode";
          };
          editor = editorPkgs.vscode-with-extensions.override {
            vscodeExtensions = [ packages.vscode-iec ];
          };
          profileID = builtins.substring 0 16 (builtins.hashString "sha256" "${editor}:${packages.naut}");
        in {
          inherit (packages) naut vscode-iec vscode-iec-vsix;
          default = packages.naut;
          vscode = pkgs.writeShellApplication {
            name = "nautilus-vscode";
            runtimeInputs = [ packages.naut ];
            text = ''
              profile="''${XDG_DATA_HOME:-$HOME/.local/share}/nautilus-vscode/${profileID}"
              exec ${editor}/bin/code --user-data-dir "$profile" "$@"
            '';
          };
        });

      apps = forAllSystems (system: {
        default = self.apps.${system}.naut;
        naut = {
          type = "app";
          program = "${self.packages.${system}.naut}/bin/naut";
          meta.description = "nautilus SCADA CLI";
        };
        vscode = {
          type = "app";
          program = "${self.packages.${system}.vscode}/bin/nautilus-vscode";
          meta.description = "VS Code with Nautilus CLI and IEC extension";
        };
      });

      checks = forAllSystems (system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          packages = packagesFor pkgs;
        in import ./nix/checks.nix { inherit pkgs packages; });

      devShells = forAllSystems (system:
        let pkgs = nixpkgs.legacyPackages.${system};
        in {
          default = pkgs.mkShell {
            packages = with pkgs; [ go gopls nodejs_22 vsce nixfmt git ];
            GOTOOLCHAIN = "local";
          };
        });

      overlays.default = final: _prev:
        let packages = packagesFor final;
        in {
          nautilus = packages.naut;
          nautilus-vscode = packages.vscode-iec;
        };
    };
}
