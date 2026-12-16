{
  description = "v-sftp — self-hosted SFTP with Couchbase Lite document-and-blob storage";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-25.11";

  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
    in {
      packages = forAllSystems (system:
        let
          pkgs = import nixpkgs { inherit system; };
          package = pkgs.buildGoModule {
            pname = "v-sftp";
            version = "0.1.0";
            src = self;
            subPackages = [ "." ];
            # Fixed-output hash for the module dependency closure recorded by go.sum.
            vendorHash = "sha256-iznushAI2ENHpm7fNT6uGCe8XpnqXWi0QIlAkjJl+tc=";
            ldflags = [ "-s" "-w" ];
            doCheck = true;
            postInstall = ''
              install -Dm644 ${self}/man/v-sftp.1 $out/share/man/man1/v-sftp.1
              install -Dm644 ${self}/man/v-sftp-mount-couchbase-fuse.1 $out/share/man/man1/v-sftp-mount-db-fuse.1
              install -Dm644 ${self}/packaging/v-sftp.service $out/lib/systemd/system/v-sftp.service
              install -Dm644 ${self}/packaging/v-sftp.env.example $out/share/doc/v-sftp/v-sftp.env.example
            '';
            meta = with pkgs.lib; {
              description = "Self-hosted SFTP server with Couchbase Lite filesystem and SQL account storage";
              homepage = "https://zharia.github.io/v-sftp/";
              license = licenses.mit;
              platforms = platforms.linux;
              mainProgram = "v-sftp";
            };
          };
        in { default = package; v-sftp = package; });

      apps = forAllSystems (system: {
        default = {
          type = "app";
          program = "${self.packages.${system}.default}/bin/v-sftp";
        };
      });

      devShells = forAllSystems (system:
        let pkgs = import nixpkgs { inherit system; };
        in {
          default = pkgs.mkShell {
            packages = with pkgs; [ go gopls nixfmt ];
            shellHook = ''
              echo "v-sftp development shell"
              echo "Run: go test ./... && go vet ./... && go build ./..."
            '';
          };
        });

      nixosModules.default = { config, lib, pkgs, ... }:
        let cfg = config.services.v-sftp;
        in {
          options.services.v-sftp = {
            enable = lib.mkEnableOption "v-sftp SFTP server";
            package = lib.mkOption {
              type = lib.types.package;
              default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
              description = "The v-sftp package to run.";
            };
            environmentFile = lib.mkOption {
              type = lib.types.nullOr lib.types.str;
              default = null;
              description = "Optional systemd EnvironmentFile containing v-sftp settings.";
            };
            listenAddress = lib.mkOption {
              type = lib.types.str;
              default = "0.0.0.0:2022";
              description = "SSH/SFTP listen address.";
            };
          };
          config = lib.mkIf cfg.enable {
            users.groups.v-sftp = {};
            users.users.v-sftp = {
              isSystemUser = true;
              group = "v-sftp";
              home = "/var/lib/v-sftp";
              createHome = true;
            };
            systemd.services.v-sftp = {
              description = "v-sftp secure file transfer server";
              wantedBy = [ "multi-user.target" ];
              after = [ "network-online.target" ];
              wants = [ "network-online.target" ];
              serviceConfig = {
                ExecStart = "${cfg.package}/bin/v-sftp";
                User = "v-sftp";
                Group = "v-sftp";
                StateDirectory = "v-sftp";
                LogsDirectory = "v-sftp";
                Environment = [
                  "DB_TYPE=sqlite"
                  "DB_DSN=/var/lib/v-sftp/sftp.db"
                  "LISTEN_ADDR=${cfg.listenAddress}"
                  "HOST_KEY_PATH=/var/lib/v-sftp/host_key"
                  "STORAGE_DB_DIR=/var/lib/v-sftp/storage"
                  "STORAGE_DB_NAME=v-sftp"
                  "LOG_PATH=/var/log/v-sftp/sftp.log"
                ];
                EnvironmentFile = lib.optional (cfg.environmentFile != null) cfg.environmentFile;
                Restart = "on-failure";
                RestartSec = "3s";
                NoNewPrivileges = true;
                ProtectSystem = "strict";
                ProtectHome = true;
                ReadWritePaths = [ "/var/lib/v-sftp" "/var/log/v-sftp" ];
                UMask = "0077";
              };
            };
          };
        };
    };
}
