# An orb in Incus. The network is as in Incus' own NixOS image.
{
  imports = [ ./machine.nix ];

  installer.cloneConfig = false; # there is no configuration.nix to keep

  networking = {
    dhcpcd.enable = false;
    useDHCP = false;
    useHostResolvConf = false;
  };
  systemd.network = {
    enable = true;
    networks."50-eth0" = {
      matchConfig.Name = "eth0";
      networkConfig = {
        DHCP = "ipv4";
        IPv6AcceptRA = true;
      };
      # A new copy has the base's machine ID for a moment, but never its address.
      dhcpV4Config.ClientIdentifier = "mac";
      linkConfig.RequiredForOnline = "routable";
    };
  };
}
