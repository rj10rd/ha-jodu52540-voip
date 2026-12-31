# JODU52540 Jio VoIP & SMS — Home Assistant Add-on Repository

Home Assistant OS (`amd64`) add-on repository for running a **Jio VoWiFi (ePDG/IMS) → SIP + HTTP SMS Gateway** with a **JODU52540** ODU (`192.168.225.1:2323`), designed to pair with **HA-Phone (`iron-exx/HA-Phone`)** and Home Assistant REST SMS sensors/automations.

## Installation in Home Assistant

1. Go to **Settings → Add-ons → Add-on Store**.
2. Click the **⋮** menu (top right) → **Repositories**.
3. Paste this repository URL and click **Add**.
4. Find **JODU52540 Jio VoIP & SMS Gateway** in the Add-on Store and click **Install**.
5. See [`jodu52540_voip/README.md`](jodu52540_voip/README.md) for HA-Phone SIP trunk setup and [`jodu52540_voip/HA_CONFIGURATION.yaml`](jodu52540_voip/HA_CONFIGURATION.yaml) for SMS + Alexa announcements.
