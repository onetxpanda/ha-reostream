# Reostream (Home Assistant App)

Single-instance Home Assistant app based on [VoltTech21/reostream](https://github.com/VoltTech21/reostream) (AGPL v3) extended with:

- Full ONVIF Device/Media/Snapshot/WS-Discovery support for all configured Reolink cameras (PTZ and non-PTZ).
- Per-camera isolated `macvlan` + Linux network namespace + `udhcpc` DHCP client inside one single app, giving each Reolink camera its own permanent virtual MAC, DHCP lease (pin-able in your router's DHCP server), ONVIF (`:8000`), WS-Discovery (`UDP 3702`), and RTSP (`:554`) for UniFi Protect adoption while maintaining **one** Baichuan TCP `9000` connection per physical camera.
- Local RTSP (`:8561`) on the HA host for `go2rtc` / Frigate with zero extra hops.
