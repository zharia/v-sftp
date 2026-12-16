{
  description = "v-sftp development shell (Couchbase Lite runtime supplied by the host)";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-25.11";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
    in {
      devShells = forAllSystems (system:
        let pkgs = import nixpkgs { inherit system; };
        in {
          default = pkgs.mkShell {
            packages = with pkgs; [ go gopls nixfmt gcc pkg-config ];
            shellHook = ''
              echo "v-sftp development shell"
              echo "Couchbase Lite C 4.1.3 headers and runtime must be installed on the host."
              echo "Run: go test -short ./... && go vet ./... && go build ./..."
            '';
          };
        });
    };
}
