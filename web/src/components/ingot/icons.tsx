/**
 * Ingot Icons: original 24px line icons (1.5px stroke, round caps and joins).
 * Construction: 24 grid, 20px live area, keylines, badge zone 7px at (18,18).
 * Source set from the Loopo system; the panel-specific glyphs at the bottom follow the same grid.
 */
import { useId, type SVGProps } from "react"

type Parts = { body: React.ReactNode; badge?: "plus" | "check" }

const P = (d: string) => <path d={d} />
const ICONS = {
  home: { body: <>{P("M3.75 10.25 L12 3.75 L20.25 10.25 V18.25 Q20.25 20.25 18.25 20.25 H5.75 Q3.75 20.25 3.75 18.25 Z")}{P("M9.75 20.25 V15.75 Q9.75 13.75 12 13.75 Q14.25 13.75 14.25 15.75 V20.25")}</> },
  search: { body: <><circle cx="11" cy="11" r="6.25" />{P("M15.75 15.75 L20.25 20.25")}</> },
  bell: { body: <>{P("M6.25 16.5 V11 A5.75 5.75 0 0 1 17.75 11 V16.5 L19.25 18.25 H4.75 Z")}{P("M10 20.75 H14")}{P("M12 3.75 V5.25")}</> },
  "chart-capsule": { body: <><rect x="4.75" y="13.25" width="3.5" height="7" rx="1.75" /><rect x="10.25" y="8.75" width="3.5" height="11.5" rx="1.75" /><rect x="15.75" y="3.75" width="3.5" height="16.5" rx="1.75" /></> },
  invoice: { body: <><rect x="4.75" y="2.75" width="14.5" height="18.5" rx="2" />{P("M8.5 7.75 H15.5")}{P("M8.5 11.75 H15.5")}{P("M8.5 15.75 H12.5")}</> },
  "invoice-add": { body: <><rect x="4.75" y="2.75" width="14.5" height="18.5" rx="2" />{P("M8.5 7.75 H15.5")}{P("M8.5 11.75 H13")}</>, badge: "plus" as const },
  user: { body: <><circle cx="12" cy="8" r="3.75" />{P("M4.75 20.25 Q4.75 14.25 12 14.25 Q19.25 14.25 19.25 20.25 Z")}</> },
  "user-check": { body: <><circle cx="11" cy="8" r="3.75" />{P("M3.75 20.25 Q3.75 14.25 11 14.25 Q18.25 14.25 18.25 20.25 Z")}</>, badge: "check" as const },
  wrench: { body: P("M14.7 6.3 a1 1 0 0 0 0 1.4 l1.6 1.6 a1 1 0 0 0 1.4 0 l3.106 -3.105 c.32 -.322 .863 -.22 .983 .218 a6 6 0 0 1 -8.259 7.057 l-7.91 7.91 a1 1 0 0 1 -2.999 -3 l7.91 -7.91 a6 6 0 0 1 7.057 -8.259 c.438 .12 .54 .662 .219 .984 z") },
  sliders: { body: <><circle cx="8" cy="7" r="2.25" /><circle cx="16" cy="17" r="2.25" />{P("M3.75 7 H5.75")}{P("M10.25 7 H20.25")}{P("M3.75 17 H13.75")}{P("M18.25 17 H20.25")}</> },
  calendar: { body: <><rect x="3.75" y="4.75" width="16.5" height="15.5" rx="2" />{P("M3.75 9.75 H20.25")}{P("M8 2.75 V6.25")}{P("M16 2.75 V6.25")}</> },
  "calendar-check": { body: <><rect x="3.75" y="4.75" width="16.5" height="15.5" rx="2" />{P("M3.75 9.75 H20.25")}{P("M8 2.75 V6.25")}{P("M16 2.75 V6.25")}</>, badge: "check" as const },
  wallet: { body: <><rect x="3.75" y="5.75" width="16.5" height="13.5" rx="2" />{P("M14.5 10.75 H20.25 V14.25 H14.5 Q12.75 14.25 12.75 12.5 Q12.75 10.75 14.5 10.75 Z")}</> },
  "credit-card": { body: <><rect x="2.75" y="5.25" width="18.5" height="13.5" rx="2" />{P("M2.75 9.75 H21.25")}{P("M6.25 15 H9.25")}</> },
  mail: { body: <><rect x="2.75" y="4.75" width="18.5" height="14.5" rx="2" />{P("M6.25 8.75 L12 12.75 L17.75 8.75")}</> },
  chat: { body: <>{P("M4.75 5.75 Q4.75 3.75 6.75 3.75 H17.25 Q19.25 3.75 19.25 5.75 V14.25 Q19.25 16.25 17.25 16.25 H10.25 L6.25 19.75 V16.25 Q4.75 16.25 4.75 14.25 Z")}{P("M8.5 8.25 H15.5")}{P("M8.5 11.75 H13")}</> },
  folder: { body: <>{P("M2.75 7 Q2.75 4.75 5 4.75 H9.25 L11.25 6.75 H19 Q21.25 6.75 21.25 9 V17 Q21.25 19.25 19 19.25 H5 Q2.75 19.25 2.75 17 Z")}{P("M2.75 10.25 H21.25")}</> },
  layers: { body: <>{P("M12 3.75 L20.25 8 L12 12.25 L3.75 8 Z")}{P("M3.75 12 L12 16.25 L20.25 12")}{P("M3.75 16 L12 20.25 L20.25 16")}</> },
  lock: { body: <><rect x="4.75" y="10.25" width="14.5" height="10" rx="2" />{P("M12 14.25 V16.25")}{P("M8 10.25 V7.75 A4 4 0 0 1 16 7.75 V10.25")}</> },
  download: { body: <>{P("M12 3.75 V14.75")}{P("M8.25 11 L12 14.75 L15.75 11")}{P("M3.75 15.5 V18.25 Q3.75 20.25 5.75 20.25 H18.25 Q20.25 20.25 20.25 18.25 V15.5")}</> },
  sparkle: { body: <>{P("M11 4.75 C11.6 9.6 13.4 11.4 18.25 12 C13.4 12.6 11.6 14.4 11 19.25 C10.4 14.4 8.6 12.6 3.75 12 C8.6 11.4 10.4 9.6 11 4.75 Z")}{P("M18.5 3.75 V7.25")}{P("M16.75 5.5 H20.25")}</> },
  "chevron-down": { body: P("M7.75 10 L12 14.25 L16.25 10") },
  "chevron-right": { body: P("M10 7.75 L14.25 12 L10 16.25") },
  "chevron-left": { body: P("M14.25 7.75 L10 12 L14.25 16.25") },
  plus: { body: <>{P("M12 5.75 V18.25")}{P("M5.75 12 H18.25")}</> },
  minus: { body: P("M5.75 12 H18.25") },
  check: { body: P("M5.75 12.5 L10 16.5 L18.25 7.75") },
  x: { body: <>{P("M7 7 L17 17")}{P("M17 7 L7 17")}</> },
  "arrow-up-right": { body: <>{P("M7.75 16.25 L16.25 7.75")}{P("M9.25 7.75 H16.25 V14.75")}</> },
  "more-horizontal": { body: <><circle cx="6" cy="12" r="0.75" /><circle cx="12" cy="12" r="0.75" /><circle cx="18" cy="12" r="0.75" /></> },
  copy: { body: <><rect x="8.75" y="8.75" width="11.5" height="11.5" rx="2" />{P("M15.25 8.75 V5.75 Q15.25 3.75 13.25 3.75 H5.75 Q3.75 3.75 3.75 5.75 V13.25 Q3.75 15.25 5.75 15.25 H8.75")}</> },
  code: { body: <>{P("M8.25 7.75 L3.75 12 L8.25 16.25")}{P("M15.75 7.75 L20.25 12 L15.75 16.25")}{P("M13.25 4.75 L10.75 19.25")}</> },
  image: { body: <><rect x="3.75" y="4.75" width="16.5" height="14.5" rx="2" /><circle cx="9" cy="10" r="1.75" />{P("M3.75 16.5 L8.75 13.25 L12.25 15.75 L15.75 12.25 L20.25 16")}</> },
  "arrow-up": { body: <>{P("M12 19.25 V4.75")}{P("M5.75 11 L12 4.75 L18.25 11")}</> },
  sun: { body: <><circle cx="12" cy="12" r="3.75" />{P("M12 2.75 V4.5")}{P("M12 19.5 V21.25")}{P("M2.75 12 H4.5")}{P("M19.5 12 H21.25")}{P("M5.4 5.4 L6.6 6.6")}{P("M17.4 17.4 L18.6 18.6")}{P("M5.4 18.6 L6.6 17.4")}{P("M17.4 6.6 L18.6 5.4")}</> },
  moon: { body: P("M19.5 14.5 A8 8 0 1 1 9.5 4.5 A6.25 6.25 0 0 0 19.5 14.5 Z") },
  monitor: { body: <><rect x="3.75" y="4.75" width="16.5" height="11.5" rx="2" />{P("M9 20.25 H15")}{P("M12 16.25 V20.25")}</> },
  // Panel glyphs, same grid and stroke.
  server: { body: <><rect x="3.75" y="3.75" width="16.5" height="6.5" rx="2" /><rect x="3.75" y="13.75" width="16.5" height="6.5" rx="2" />{P("M7.25 6.75 H7.3")}{P("M7.25 16.75 H7.3")}</> },
  globe: { body: <><circle cx="12" cy="12" r="8.25" />{P("M3.75 12 H20.25")}{P("M12 3.75 Q15.5 8 15.5 12 Q15.5 16 12 20.25 Q8.5 16 8.5 12 Q8.5 8 12 3.75 Z")}</> },
  shield: { body: <>{P("M12 3.25 L19.25 5.75 V11.25 Q19.25 16.75 12 20.75 Q4.75 16.75 4.75 11.25 V5.75 Z")}{P("M9 12 L11.25 14.25 L15.25 10")}</> },
  terminal: { body: <><rect x="2.75" y="4.75" width="18.5" height="14.5" rx="2" />{P("M6.75 9.25 L9.75 12 L6.75 14.75")}{P("M12.25 14.75 H17.25")}</> },
  database: { body: <><ellipse cx="12" cy="6" rx="7.25" ry="2.75" />{P("M4.75 6 V18 Q4.75 20.75 12 20.75 Q19.25 20.75 19.25 18 V6")}{P("M4.75 12 Q4.75 14.75 12 14.75 Q19.25 14.75 19.25 12")}</> },
  box: { body: <>{P("M12 3.25 L20.25 7.5 V16.5 L12 20.75 L3.75 16.5 V7.5 Z")}{P("M3.75 7.5 L12 11.75 L20.25 7.5")}{P("M12 11.75 V20.75")}</> },
  cpu: { body: <><rect x="6.75" y="6.75" width="10.5" height="10.5" rx="2" />{P("M9.75 3.75 V6.75")}{P("M14.25 3.75 V6.75")}{P("M9.75 17.25 V20.25")}{P("M14.25 17.25 V20.25")}{P("M3.75 9.75 H6.75")}{P("M3.75 14.25 H6.75")}{P("M17.25 9.75 H20.25")}{P("M17.25 14.25 H20.25")}</> },
  activity: { body: P("M3.75 12.25 H7.25 L9.75 6.25 L14.25 17.75 L16.75 12.25 H20.25") },
  users: { body: <><circle cx="9" cy="8.25" r="3.25" />{P("M3.25 19.25 Q3.25 14 9 14 Q14.75 14 14.75 19.25")}{P("M15.25 5.25 Q17.75 5.75 17.75 8.25 Q17.75 10.75 15.25 11.25")}{P("M17.25 14.25 Q20.75 15.25 20.75 19.25")}</> },
  key: { body: <><circle cx="8" cy="12" r="4" />{P("M11 12 H20.25")}{P("M17.25 12 V15")}{P("M20.25 12 V14.25")}</> },
  file: { body: <>{P("M6.25 3.75 H13.25 L18.25 8.75 V18.25 Q18.25 20.25 16.25 20.25 H7.75 Q5.75 20.25 5.75 18.25 V5.75 Q5.75 3.75 6.25 3.75 Z")}{P("M13.25 3.75 V8.75 H18.25")}</> },
  refresh: { body: <>{P("M19.25 12 A7.25 7.25 0 1 1 16.5 6.3")}{P("M19.25 4.75 V8.5 H15.5")}</> },
  play: { body: P("M8.25 5.75 L18.25 12 L8.25 18.25 Z") },
  power: { body: <>{P("M12 3.75 V11.25")}{P("M7.25 6.75 A7.25 7.25 0 1 0 16.75 6.75")}</> },
  trash: { body: <>{P("M4.75 6.75 H19.25")}{P("M9.25 6.75 V4.75 H14.75 V6.75")}{P("M6.75 6.75 L7.5 19.25 H16.5 L17.25 6.75")}</> },
  edit: { body: <>{P("M4.75 19.25 H9.25 L18.5 9.75 L14.25 5.5 L4.75 14.75 Z")}{P("M12.75 7 L17 11.25")}</> },
  external: { body: <>{P("M10.25 5.75 H6.25 Q4.75 5.75 4.75 7.25 V17.75 Q4.75 19.25 6.25 19.25 H16.75 Q18.25 19.25 18.25 17.75 V13.75")}{P("M13.75 4.75 H19.25 V10.25")}{P("M19.25 4.75 L11.5 12.5")}</> },
  alert: { body: <>{P("M12 4 L21 19.25 H3 Z")}{P("M12 10 V13.75")}{P("M12 16.75 V16.8")}</> },
  "map-pin": { body: <>{P("M12 21 Q5.25 14.75 5.25 9.75 A6.75 6.75 0 0 1 18.75 9.75 Q18.75 14.75 12 21 Z")}<circle cx="12" cy="9.75" r="2.25" /></> },
  filter: { body: P("M4 5.75 H20 L14 12.75 V18.75 L10 16.75 V12.75 Z") },
  clock: { body: <><circle cx="12" cy="12" r="8.25" />{P("M12 7.5 V12 L15 14")}</> },
  "arrow-left": { body: <>{P("M19.25 12 H5.25")}{P("M11 6 L5.25 12 L11 18")}</> },
  menu: { body: <>{P("M4.75 7.25 H19.25")}{P("M4.75 12 H19.25")}{P("M4.75 16.75 H19.25")}</> },
  logout: { body: <>{P("M14.25 4.75 H18.25 Q19.25 4.75 19.25 5.75 V18.25 Q19.25 19.25 18.25 19.25 H14.25")}{P("M10 8 L5.75 12 L10 16")}{P("M5.75 12 H14.5")}</> },
} satisfies Record<string, Parts>

export type IconName = keyof typeof ICONS
export const iconNames = Object.keys(ICONS) as IconName[]

export interface IconProps extends Omit<SVGProps<SVGSVGElement>, "name"> {
  name: IconName
  size?: number
  strokeWidth?: number
}

export function Icon({ name, size = 20, strokeWidth = 1.5, ...rest }: IconProps) {
  const icon: Parts = ICONS[name]
  const maskId = useId()
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      {...rest}
    >
      {icon.badge ? (
        <>
          <mask id={maskId}>
            <rect width="24" height="24" fill="#fff" />
            <circle cx="18" cy="18" r="5" fill="#000" />
          </mask>
          <g mask={`url(#${maskId})`}>{icon.body}</g>
          {icon.badge === "plus" ? (
            <>
              {P("M18 15.5 V20.5")}
              {P("M15.5 18 H20.5")}
            </>
          ) : (
            P("M15.75 18.25 L17.25 19.75 L20.25 16.5")
          )}
        </>
      ) : (
        icon.body
      )}
    </svg>
  )
}
