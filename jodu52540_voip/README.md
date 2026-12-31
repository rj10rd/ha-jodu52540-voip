# JODU52540 Jio VoIP & SMS Gateway — Home Assistant OS (amd64) Add-on

Runs the Jio VoWiFi (ePDG/IMS) → SIP + HTTP SMS gateway directly on your **HAOS amd64** server, using `/usr/bin/atcli` on your **JODU52540** over Telnet (`192.168.225.1:2323`), and connects into **HA-Phone (`iron-exx/HA-Phone`)** as a SIP Trunk.

---

## Step 1 — Copy Add-on to HAOS

Copy this entire `jodu52540_voip` folder into `/addons/jodu52540_voip` on your Home Assistant OS machine (using the Samba share add-on, Terminal & SSH add-on, or `scp`).

Then in Home Assistant:
1. Go to **Settings → Add-ons → Add-on Store**.
2. Click the **⋮** menu (top right) → **Check for updates** (or reload).
3. Under **Local add-ons**, open **JODU52540 Jio VoIP & SMS Gateway** and click **Install** (first build compiles the Go + `libopencore-amrnb` binary on HAOS, ~1–2 minutes).
4. Open the **Configuration** tab:
   - `odu_telnet_addr`: `192.168.225.1:2323`
   - `sip_ip`: `auto` (or set your HAOS LAN IP explicitly, e.g. `192.168.225.x`)
   - `sip_port`: `5065` (keeps `5060` free for HA-Phone's Asterisk)
   - `api_addr`: `127.0.0.1:18088`
   - `sip_password`: leave empty to auto-generate a 36-char password (printed in the add-on **Log** tab on start)
5. Start the add-on and check the **Log** tab for:
   - `ODU modem reachable...`
   - `Carrier tunnel CONNECTED`
   - `IMS registered true`
   - Copy the `SIP Pass` printed in the log.

---

## Step 2 — Connect to HA-Phone (`iron-exx/HA-Phone`)

1. Install **HA-Phone** from `https://github.com/iron-exx/HA-Phone` in Home Assistant.
2. Open HA-Phone → **SIP Trunks → Add Trunk**:
   - **Host / Registrar / Outbound Proxy:** `<your-HAOS-LAN-IP>` (or `127.0.0.1`)
   - **Port:** `5065`
   - **Transport:** `UDP`
   - **Username / Auth ID:** `phone`
   - **Password:** `<SIP Pass from add-on logs>`
   - **Codec:** `PCMU` (`ulaw`)
   - **DTMF Mode:** `RFC 4733` (`rfc4733`)
3. Set up:
   - **Inbound Route:** Route incoming calls from this trunk to your extension(s), ring group, or **HA-Phone Android Companion App**.
   - **Outbound Route:** Route dialed numbers out through this trunk.

---

## Step 3 — Enable SMS & Alexa Announcements in Home Assistant

1. Add the snippets from `HA_CONFIGURATION.yaml` to your Home Assistant `configuration.yaml` and restart Home Assistant.
2. You now get:
   - `sensor.jio_voip_ims_status` (ePDG tunnel, IMS registration, MSISDN)
   - `sensor.jio_latest_sms` (latest SMS sender & body)
   - `rest_command.send_jio_sms` (send SMS from any dashboard card or automation)
3. **Alexa integration:**
   - Install **Alexa Media Player** (via HACS) to announce incoming SMS messages (and incoming call alerts via HA-Phone/Asterisk webhooks) on your Echo speakers.
   - Note: Echo speakers cannot register natively as two-way SIP phones; for hands-free calling, use the **HA-Phone Android Companion App**, a SIP desk phone, or a Grandstream ATA + cordless speakerphone.
