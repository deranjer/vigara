---
title: "Web metric explorer"
---

Open **Devices**, choose a device, then open **Metrics**. Use **Source** to narrow the list to agent or SNMP metrics, select up to five metric names, and use **Series** to isolate an individual disk, interface, container, or other label set. Select a series and choose **Create alert** to set a threshold for it. The resulting rule is available under **Alerts → Rules**.

Device history uses Mantine LineChart. Select up to five metric names; label variants remain separate lines (64 total series and 20,000 returned points maximum). Hover shows original values, units, labels and local timestamps. Mixed units automatically use independently normalized lines; this compares timing/shape, not absolute magnitude. Constant normalized series appear at 50. Single-unit series can use their real scale. Missing buckets remain gaps.

Choose **Custom interval**, enter **Start** and **End** in the displayed time zone, and select **Apply**. Drag across the plot to zoom and use **Reset zoom** to return to the previous range. Exact bounds filter raw observations. Retained hourly summaries are included only when the full hour fits, so a partial hour cannot be reconstructed from a summary. Mixed-resolution charts preserve recent minute data alongside older hourly summaries.

History API retains the legacy `range`/`metric` query. It additionally accepts paired RFC3339 `start`/`end` values and up to five repeated `metrics` parameters. Intervals must be positive, at most 365 days, and end no more than one minute in the future. Presets include 90 days and one year. Wide multi-series charts combine whole hours to stay within the 20,000-point limit; zooming restores stored detail. Raw detail defaults to 30 days, followed by hourly summaries through day 365. Authentication and origin checks still apply.

Network values are stored in bytes per second (`By/s`) but displayed as B/s, kB/s, MB/s, GB/s, kb/s, Mb/s or Gb/s. Units use decimal prefixes; bit units multiply bytes by eight. CPU cores in use is explicitly an estimate from total CPU-capacity percentage times reported logical CPU count. Disk totals are shown only when reported.

`GET /api/version` reports the running server version/revision. Builds default to `dev`; release builds can set `-ldflags "-X main.version=1.2.3 -X main.revision=COMMIT"`. The sidebar checks the fixed public deranjer/vigara GitHub release endpoint with a timeout and five-minute cache, supports a manual recheck, and compares semantic versions. No release, development/uncomparable version and unavailable checks are distinct states.

The device page opens on **Overview**. It shows status and reported system information. Available hardware details depend on the operating system and whether the device is a virtual machine. See [device hardware inventory](./agent.md#device-hardware-inventory). The other device tabs are **Metrics**, **Containers**, **Backups**, and **Settings**. Device settings include the expected-awake schedule and show current and upcoming maintenance windows.

The main **Overview** shows devices, issues that need attention, top containers by memory, and recent activity. Use **Alerts** to review incidents across devices. To enroll a device, see [Quick start](./quick-start.md#enroll-a-device).
