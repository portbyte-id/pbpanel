import type { IconName } from "@/components/ingot/icons"

/**
 * The navigation model. Pages are grouped by what the operator is doing, not by
 * the milestone that built them. `description` is the one-line subtitle the
 * header shows under the page title and the command palette shows beside the name.
 */
export interface NavItem {
  label: string
  icon: IconName
  path: string
  description: string
  /** Extra words the command palette matches on. */
  keywords?: string
}

export interface NavGroup {
  label: string
  items: NavItem[]
}

/** Sections for future milestones. Rendered disabled, with the milestone as the hint. */
export interface FutureSection {
  label: string
  icon: IconName
  milestone: string
}

export const futureSections: FutureSection[] = []

export const navGroups: NavGroup[] = [
  {
    label: "Overview",
    items: [
      {
        label: "Dashboard",
        icon: "home",
        path: "/dashboard",
        description: "Health, resources and what needs attention",
        keywords: "home status cpu memory",
      },
      {
        label: "Monitoring",
        icon: "chart-capsule",
        path: "/monitoring",
        description: "CPU, memory, load, network and disk history over a preset or custom dates",
        keywords: "history metrics charts graph cpu memory load disk network date range period",
      },
      {
        label: "Services",
        icon: "server",
        path: "/services",
        description: "System services, containers and apps, with start, stop and restart",
        keywords: "systemd containers restart",
      },
      {
        label: "Jobs",
        icon: "activity",
        path: "/jobs",
        description: "Background work running now, and the output of recent jobs",
        keywords: "tasks background progress output watch queue",
      },
    ],
  },
  {
    label: "Web",
    items: [
      { label: "Sites", icon: "globe", path: "/sites", description: "Domains served by nginx", keywords: "domains vhost" },
      { label: "Files", icon: "folder", path: "/files", description: "Browse, edit and upload files", keywords: "file manager upload" },
      { label: "TLS", icon: "lock", path: "/tls", description: "Certificates and renewals", keywords: "ssl https acme letsencrypt" },
      { label: "Runtimes", icon: "cpu", path: "/runtimes", description: "Nginx, PHP and Node.js: versions, builds and settings", keywords: "nginx php node fpm ini config reload docker image nvm" },
      { label: "Store", icon: "box", path: "/store", description: "Engines and runtimes the panel installs for this host", keywords: "install engine appsec open-appsec agent firewall" },
    ],
  },
  {
    label: "Server",
    items: [
      { label: "Security", icon: "check", path: "/security", description: "What to fix first: updates, SSH, exposure, file changes and the panel itself", keywords: "hardening score audit scan malware integrity patches" },
      { label: "Firewall", icon: "shield", path: "/firewall", description: "Open ports and rules", keywords: "iptables ports" },
      { label: "SSH", icon: "key", path: "/ssh", description: "SSH login attempts, failed and succeeded", keywords: "sshd auth login security brute force attempts journal" },
      { label: "Cron", icon: "clock", path: "/cron", description: "Scheduled jobs and their run history", keywords: "schedule" },
      { label: "Disk", icon: "database", path: "/disk", description: "What fills each disk: folders, owners, growth and cleanups", keywords: "disk space usage du storage cleanup logs builds docker folders" },
      { label: "Notifications", icon: "bell", path: "/notifications", description: "Alerts, channels and the delivery log", keywords: "alerts email webhook telegram discord bell" },
      { label: "Docker", icon: "layers", path: "/docker", description: "Containers, images and volumes, with live resource use", keywords: "containers images volumes stats compose" },
      {
        label: "WAF",
        icon: "filter",
        path: "/waf",
        description: "Live traffic, where requests come from, firewall events, the WAF audit, bot blocking and the block page",
        keywords: "traffic requests monitor modsecurity bot block map country sources protection page audit",
      },
      { label: "Logs", icon: "terminal", path: "/logs", description: "Live and recent log files", keywords: "tail" },
    ],
  },
  {
    label: "Panel",
    items: [
      { label: "Settings", icon: "sliders", path: "/settings", description: "Panel configuration", keywords: "config env" },
      { label: "Audit", icon: "file", path: "/audit", description: "Who changed what, and when", keywords: "log history" },
      { label: "Backups", icon: "copy", path: "/backups", description: "Encrypted copies of the panel's configuration, and their schedule", keywords: "backup restore archive passphrase recovery" },
    ],
  },
]

/** Every page, flat, in nav order. */
export const builtSections: NavItem[] = navGroups.flatMap((g) => g.items)

/** The nav entry for a pathname (`/sites/example.com` belongs to Sites), or null. */
export function navItemFor(path: string): NavItem | null {
  return builtSections.find((item) => path === item.path || path.startsWith(`${item.path}/`)) ?? null
}
