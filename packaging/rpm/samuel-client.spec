%global __strip /bin/true
%global debug_package %{nil}
%global source_date_epoch_from_changelog 0

Name:           samuel-client
Version:        %{app_version}
Release:        %{app_release}%{?dist}
Summary:        Minecraft and Rusted Warfare launcher for the MatchCore ecosystem
License:        AGPL-3.0-only
URL:            https://github.com/CoreMatch/SamuelClient
Source0:        samuel-client
Source1:        samuel-client.desktop
Source2:        LICENSE
Source3:        samuel-client.png
Requires:       xdg-utils

%description
Minecraft and Rusted Warfare launcher for the MatchCore ecosystem.

%install
install -Dm0755 %{SOURCE0} %{buildroot}%{_bindir}/%{name}
install -Dm0644 %{SOURCE1} %{buildroot}%{_datadir}/applications/%{name}.desktop
install -Dm0644 %{SOURCE2} %{buildroot}%{_licensedir}/%{name}/LICENSE
install -Dm0644 %{SOURCE3} %{buildroot}%{_datadir}/icons/hicolor/256x256/apps/%{name}.png

%files
%license %{_licensedir}/%{name}/LICENSE
%{_bindir}/%{name}
%{_datadir}/applications/%{name}.desktop
%{_datadir}/icons/hicolor/256x256/apps/%{name}.png
