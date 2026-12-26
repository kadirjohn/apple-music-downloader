import { useId, type SVGProps } from 'react'

type BrandProps = Omit<SVGProps<SVGSVGElement>, 'width' | 'height'> & {
  size?: number
  /** Plays the one-shot first-load assembly choreography; respects prefers-reduced-motion. */
  animated?: boolean
}

const SQUIRCLE_PATH =
  'M 506.00,256.00 L 505.83,328.40 L 505.32,353.49 L 504.47,371.93 L 503.28,386.99 L 501.75,399.89 L 499.87,411.24 L 497.63,421.39 L 495.03,430.57 L 492.07,438.93 L 488.73,446.57 L 485.01,453.59 L 480.89,460.03 L 476.35,465.95 L 471.38,471.38 L 465.95,476.35 L 460.03,480.89 L 453.59,485.01 L 446.57,488.73 L 438.93,492.07 L 430.57,495.03 L 421.39,497.63 L 411.24,499.87 L 399.89,501.75 L 386.99,503.28 L 371.93,504.47 L 353.49,505.32 L 328.40,505.83 L 256.00,506.00 L 183.60,505.83 L 158.51,505.32 L 140.07,504.47 L 125.01,503.28 L 112.11,501.75 L 100.76,499.87 L 90.61,497.63 L 81.43,495.03 L 73.07,492.07 L 65.43,488.73 L 58.41,485.01 L 51.97,480.89 L 46.05,476.35 L 40.62,471.38 L 35.65,465.95 L 31.11,460.03 L 26.99,453.59 L 23.27,446.57 L 19.93,438.93 L 16.97,430.57 L 14.37,421.39 L 12.13,411.24 L 10.25,399.89 L 8.72,386.99 L 7.53,371.93 L 6.68,353.49 L 6.17,328.40 L 6.00,256.00 L 6.17,183.60 L 6.68,158.51 L 7.53,140.07 L 8.72,125.01 L 10.25,112.11 L 12.13,100.76 L 14.37,90.61 L 16.97,81.43 L 19.93,73.07 L 23.27,65.43 L 26.99,58.41 L 31.11,51.97 L 35.65,46.05 L 40.62,40.62 L 46.05,35.65 L 51.97,31.11 L 58.41,26.99 L 65.43,23.27 L 73.07,19.93 L 81.43,16.97 L 90.61,14.37 L 100.76,12.13 L 112.11,10.25 L 125.01,8.72 L 140.07,7.53 L 158.51,6.68 L 183.60,6.17 L 256.00,6.00 L 328.40,6.17 L 353.49,6.68 L 371.93,7.53 L 386.99,8.72 L 399.89,10.25 L 411.24,12.13 L 421.39,14.37 L 430.57,16.97 L 438.93,19.93 L 446.57,23.27 L 453.59,26.99 L 460.03,31.11 L 465.95,35.65 L 471.38,40.62 L 476.35,46.05 L 480.89,51.97 L 485.01,58.41 L 488.73,65.43 L 492.07,73.07 L 495.03,81.43 L 497.63,90.61 L 499.87,100.76 L 501.75,112.11 L 503.28,125.01 L 504.47,140.07 L 505.32,158.51 L 505.83,183.60 Z'

const WING_PATH =
  'M 262.00,149.56 A 20.00,20.00 0 0,1 276.34,130.38 L 393.38,95.85 A 17.21,17.21 0 0,1 415.20,115.34 L 411.88,134.26 A 18.00,18.00 0 0,1 399.67,148.28 L 272.45,189.24 A 8.00,8.00 0 0,1 262.00,181.63 Z'

const WING_HI_PATH =
  'M 262.00,146.68 A 16.15,16.15 0 0,1 273.58,131.19 L 410.05,90.93 A 6.68,6.68 0 0,1 418.56,98.27 L 417.35,106.92 A 4.00,4.00 0 0,1 414.62,110.17 L 264.62,158.91 A 2.00,2.00 0 0,1 262.00,157.01 Z'

const BAR_PATH =
  'M 316.00,198.72 A 11.00,11.00 0 0,1 323.66,188.24 L 391.24,166.73 A 6.86,6.86 0 0,1 400.08,174.44 L 399.13,179.91 A 11.00,11.00 0 0,1 391.64,188.52 L 326.06,209.47 A 7.71,7.71 0 0,1 316.00,202.12 Z'

function BrandDefs({ uid, withPlate }: { uid: string; withPlate: boolean }) {
  return (
    <defs>
      {withPlate && (
        <linearGradient id={`${uid}-bg`} x1="8%" y1="0%" x2="92%" y2="100%">
          <stop offset="0%" stopColor="#FA4E6A" />
          <stop offset="52%" stopColor="#E61E3F" />
          <stop offset="100%" stopColor="#BC0F2E" />
        </linearGradient>
      )}
      <linearGradient id={`${uid}-f1-hi`} x1="0%" y1="0%" x2="100%" y2="85%">
        <stop offset="0%" stopColor="#FFFFFF" />
        <stop offset="100%" stopColor="#FFF8FA" />
      </linearGradient>
      <linearGradient id={`${uid}-f1-lo`} x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stopColor="#F9E8EC" />
        <stop offset="100%" stopColor="#E6C7D1" />
      </linearGradient>
      <linearGradient id={`${uid}-acc-hi`} x1="0%" y1="0%" x2="100%" y2="85%">
        <stop offset="0%" stopColor="#FFEAF0" />
        <stop offset="100%" stopColor="#FFCCD9" />
      </linearGradient>
      <linearGradient id={`${uid}-acc-lo`} x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stopColor="#FBC0CE" />
        <stop offset="100%" stopColor="#ED92A9" />
      </linearGradient>
      <linearGradient id={`${uid}-stem`} x1="0%" y1="0%" x2="100%" y2="0%">
        <stop offset="0%" stopColor="#FFFFFF" />
        <stop offset="55%" stopColor="#F8E9ED" />
        <stop offset="100%" stopColor="#E3C4CE" />
      </linearGradient>
      <linearGradient id={`${uid}-disc`} x1="16%" y1="6%" x2="84%" y2="94%">
        <stop offset="0%" stopColor="#FFFFFF" />
        <stop offset="55%" stopColor="#F9ECEF" />
        <stop offset="100%" stopColor="#E5C8D1" />
      </linearGradient>
      <linearGradient id={`${uid}-dish`} x1="16%" y1="10%" x2="84%" y2="90%">
        <stop offset="0%" stopColor="#E2BFC9" />
        <stop offset="52%" stopColor="#F6E5EA" />
        <stop offset="100%" stopColor="#FFFFFF" />
      </linearGradient>
      <radialGradient id={`${uid}-core-sh`} cx="50%" cy="54%" r="50%">
        <stop offset="68%" stopColor="#5E0416" stopOpacity="0.24" />
        <stop offset="100%" stopColor="#5E0416" stopOpacity="0" />
      </radialGradient>
      <radialGradient id={`${uid}-dome`} cx="34%" cy="28%" r="68%">
        <stop offset="0%" stopColor="#FF8CA0" />
        <stop offset="32%" stopColor="#F2294C" />
        <stop offset="72%" stopColor="#CC1334" />
        <stop offset="100%" stopColor="#990924" />
      </radialGradient>
      <linearGradient id={`${uid}-ao`} x1="0%" y1="0%" x2="0%" y2="100%">
        <stop offset="0%" stopColor="#5E0416" stopOpacity="0.28" />
        <stop offset="100%" stopColor="#5E0416" stopOpacity="0" />
      </linearGradient>
      <radialGradient id={`${uid}-disc-ao`} cx="50%" cy="50%" r="50%">
        <stop offset="86%" stopColor="#5E0416" stopOpacity="0.25" />
        <stop offset="100%" stopColor="#5E0416" stopOpacity="0" />
      </radialGradient>
      <clipPath id={`${uid}-sclip`}>
        <rect x="262" y="152.61" width="40" height="171.39" />
      </clipPath>
      {withPlate && (
        <filter id={`${uid}-sh`} x="-12%" y="-10%" width="128%" height="128%">
          <feDropShadow dx="0" dy="8" stdDeviation="10" floodColor="#3D030E" floodOpacity="0.22" />
        </filter>
      )}
    </defs>
  )
}

function BrandLayers({ uid }: { uid: string }) {
  return (
    <>
      <g className="amdl-stem">
        <path d="M 262.00,152.61 L 302.00,152.61 L 302.00,324.00 L 262.00,324.00 Z" fill={`url(#${uid}-stem)`} />
        <line x1="264.80" y1="196.61" x2="264.80" y2="240.01" stroke="#FFFFFF" strokeWidth="1.5" strokeLinecap="round" opacity="0.48" />
        <polygon points="262.00,189.61 302.00,177.81 302.00,202.81 262.00,214.61" fill={`url(#${uid}-ao)`} />
        <circle cx="200" cy="324" r="110" fill={`url(#${uid}-disc-ao)`} clipPath={`url(#${uid}-sclip)`} />
      </g>
      <g className="amdl-bar">
        <path d={BAR_PATH} fill={`url(#${uid}-acc-lo)`} />
        <path d={BAR_PATH} fill={`url(#${uid}-acc-hi)`} opacity="0.72" />
        <path d={BAR_PATH} fill="none" stroke="#FFFFFF" strokeWidth="1.3" opacity="0.45" />
      </g>
      <g className="amdl-wing">
        <path d={WING_PATH} fill={`url(#${uid}-f1-lo)`} />
        <path d={WING_HI_PATH} fill={`url(#${uid}-f1-hi)`} />
        <line x1="268" y1="159.76" x2="412" y2="109.40" stroke="#FFFFFF" strokeWidth="1.35" strokeLinecap="round" opacity="0.68" />
        <path d={WING_PATH} fill="none" stroke="#FFFFFF" strokeWidth="1.45" opacity="0.54" />
      </g>
      <g className="amdl-disc">
        <circle cx="200" cy="324" r="102" fill={`url(#${uid}-disc)`} />
        <circle cx="200" cy="324" r="101.2" fill="none" stroke="#FFFFFF" strokeWidth="1.6" opacity="0.62" />
        <circle cx="200" cy="324" r="74" fill={`url(#${uid}-dish)`} />
        <path d="M 150.0,378.0 A 74.0,74.0 0 0,0 254.0,274.0" fill="none" stroke="#FFFFFF" strokeWidth="1.8" strokeLinecap="round" opacity="0.53" />
      </g>
      <g className="amdl-core">
        <circle cx="202" cy="328" r="47" fill={`url(#${uid}-core-sh)`} />
        <circle cx="200" cy="324" r="35" fill={`url(#${uid}-dome)`} />
        <circle cx="200" cy="324" r="34.2" fill="none" stroke="#FFD4DE" strokeWidth="1.2" opacity="0.52" />
        <circle cx="200" cy="324" r="12.5" fill="#6B0619" />
        <path d="M 191.5,332.5 A 12.5,12.5 0 0,0 208.5,332.5" fill="none" stroke="#FFD2DC" strokeWidth="1.2" opacity="0.72" />
      </g>
    </>
  )
}

/** Monochrome Apple mark for the top-bar Music lockup; inherits text color per theme. */
export function AppleLogo({ size = 19, className = '', ...rest }: Omit<SVGProps<SVGSVGElement>, 'width' | 'height'> & { size?: number }) {
  return (
    <svg
      width={Math.round(size * 0.814 * 10) / 10}
      height={size}
      viewBox="0 0 814 1000"
      fill="currentColor"
      className={`apple-mark ${className}`.trim()}
      aria-hidden="true"
      focusable="false"
      {...rest}
    >
      <path d="M788.1 340.9c-5.8 4.5-108.2 62.2-108.2 190.5 0 148.4 130.3 200.9 134.2 202.2-.6 3.2-20.7 71.9-68.7 141.9-42.8 61.6-87.5 123.1-155.5 123.1s-85.5-39.5-164-39.5c-76 0-103.7 40.8-165.9 40.8s-105-57.8-155.5-127.4C46 790.7 0 663 0 541.8c0-207.5 135.4-317.3 269-317.3 70.1 0 128.4 46.4 172.5 46.4 42.8 0 109.6-49 192.5-49 30.8 0 108.2 2.6 168.5 80.5zm-234-181.5c31.1-36.9 53.1-88.1 53.1-139.3 0-7.1-.6-14.3-1.9-20.1-50.6 1.9-110.8 33.7-147.1 75.8-28.5 32.4-55.1 83.6-55.1 135.5 0 7.8 1.3 15.6 1.9 18.1 3.2.6 8.4 1.3 13.6 1.3 45.4 0 102.5-30.4 135.5-71.3z" />
    </svg>
  )
}

/** Theme-adaptive small project icon matching amdl-favicon-light.svg / amdl-favicon-dark.svg. */
export function BrandThemeIcon({
  theme,
  size = 24,
  className = '',
  ...rest
}: Omit<SVGProps<SVGSVGElement>, 'width' | 'height'> & { theme: 'light' | 'dark'; size?: number }) {
  const uid = useId().replace(/:/g, '')
  const dark = theme === 'dark'
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 512 512"
      className={`amdl-theme-icon ${className}`.trim()}
      aria-hidden="true"
      focusable="false"
      {...rest}
    >
      <defs>
        <linearGradient id={`${uid}-bg`} x1="8%" y1="0%" x2="92%" y2="100%">
          <stop offset="0%" stopColor={dark ? '#231C20' : '#FFFFFF'} />
          <stop offset="52%" stopColor={dark ? '#161115' : '#FAF7F8'} />
          <stop offset="100%" stopColor={dark ? '#0E0B0D' : '#F0EAED'} />
        </linearGradient>
        <linearGradient id={`${uid}-f1`} x1="0%" y1="0%" x2="100%" y2="85%">
          <stop offset="0%" stopColor={dark ? '#FFFFFF' : '#3A2D33'} />
          <stop offset="100%" stopColor={dark ? '#F2ECEF' : '#261C21'} />
        </linearGradient>
        <linearGradient id={`${uid}-acc`} x1="0%" y1="0%" x2="100%" y2="85%">
          <stop offset="0%" stopColor={dark ? '#FF7890' : '#FF6B84'} />
          <stop offset="100%" stopColor={dark ? '#F93A5B' : '#F22D4F'} />
        </linearGradient>
        <linearGradient id={`${uid}-stem`} x1="0%" y1="0%" x2="100%" y2="0%">
          <stop offset="0%" stopColor={dark ? '#FBF8F9' : '#33262C'} />
          <stop offset="55%" stopColor={dark ? '#E6DDE1' : '#20171B'} />
          <stop offset="100%" stopColor={dark ? '#C3B6BC' : '#110B0E'} />
        </linearGradient>
        <linearGradient id={`${uid}-disc`} x1="16%" y1="6%" x2="84%" y2="94%">
          <stop offset="0%" stopColor={dark ? '#FFFFFF' : '#3A2D33'} />
          <stop offset="55%" stopColor={dark ? '#EFE9EC' : '#22191D'} />
          <stop offset="100%" stopColor={dark ? '#CCC0C6' : '#100A0D'} />
        </linearGradient>
        <linearGradient id={`${uid}-dish`} x1="16%" y1="10%" x2="84%" y2="90%">
          <stop offset="0%" stopColor={dark ? '#BFB1B8' : '#0B0709'} />
          <stop offset="52%" stopColor={dark ? '#E4DCE0' : '#1D1519'} />
          <stop offset="100%" stopColor={dark ? '#FCF9FA' : '#3E3037'} />
        </linearGradient>
        <radialGradient id={`${uid}-dome`} cx="34%" cy="28%" r="68%">
          <stop offset="0%" stopColor={dark ? '#FFB0BE' : '#FFA8B8'} />
          <stop offset="32%" stopColor={dark ? '#FF6B85' : '#FF627D'} />
          <stop offset="72%" stopColor={dark ? '#EC2245' : '#E81F42'} />
          <stop offset="100%" stopColor={dark ? '#AD0C2A' : '#AB0C29'} />
        </radialGradient>
      </defs>
      <path d={SQUIRCLE_PATH} fill={`url(#${uid}-bg)`} stroke={dark ? '#3B2F36' : '#DFD5DA'} strokeWidth="9" />
      <path d="M 260.00,145.20 L 308.00,145.20 L 308.00,326.00 L 260.00,326.00 Z" fill={`url(#${uid}-stem)`} />
      <path
        d="M 320.00,195.63 A 12.50,12.50 0 0,1 328.70,183.72 L 389.89,164.18 A 7.88,7.88 0 0,1 400.08,172.88 L 399.17,178.84 A 12.50,12.50 0 0,1 390.63,188.85 L 331.43,207.84 A 8.75,8.75 0 0,1 320.00,199.50 Z"
        fill={`url(#${uid}-acc)`}
      />
      <path
        d="M 260.00,142.15 A 20.00,20.00 0 0,1 274.34,122.97 L 391.56,88.39 A 18.61,18.61 0 0,1 415.20,109.26 L 411.78,130.10 A 18.00,18.00 0 0,1 399.53,144.32 L 270.45,185.84 A 8.00,8.00 0 0,1 260.00,178.22 Z"
        fill={`url(#${uid}-f1)`}
      />
      <circle cx="196" cy="326" r="112" fill={`url(#${uid}-disc)`} />
      <circle cx="196" cy="326" r="78" fill={`url(#${uid}-dish)`} />
      <circle cx="196" cy="326" r="44" fill={`url(#${uid}-dome)`} />
      <circle cx="196" cy="326" r="17" fill={dark ? '#130E12' : '#F6F1F3'} />
    </svg>
  )
}

/** Full crimson superellipse app icon for navigation bars and auth gates. */
export function BrandIcon({ size = 30, animated = false, className = '', ...rest }: BrandProps) {
  const uid = useId().replace(/:/g, '')
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 512 512"
      className={`amdl-brand ${animated ? 'is-animated' : ''} ${className}`.trim()}
      aria-hidden="true"
      focusable="false"
      {...rest}
    >
      <BrandDefs uid={uid} withPlate />
      <path className="amdl-plate" d={SQUIRCLE_PATH} fill={`url(#${uid}-bg)`} stroke="#FF788E" strokeWidth="3.6" />
      <g filter={`url(#${uid}-sh)`}>
        <BrandLayers uid={uid} />
      </g>
    </svg>
  )
}

/** Transparent sculpted emblem for the landing hero sleeve and crimson surfaces. */
export function BrandEmblem({ size = 196, animated = false, className = '', ...rest }: BrandProps) {
  const uid = useId().replace(/:/g, '')
  return (
    <svg
      width={size}
      height={size}
      viewBox="64 56 384 396"
      className={`amdl-brand ${animated ? 'is-animated' : ''} ${className}`.trim()}
      aria-hidden="true"
      focusable="false"
      {...rest}
    >
      <BrandDefs uid={uid} withPlate={false} />
      <BrandLayers uid={uid} />
    </svg>
  )
}
