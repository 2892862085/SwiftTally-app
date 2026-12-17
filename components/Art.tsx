export function Cat({
  wink = false,
  gray = false,
  className = '',
}: {
  wink?: boolean
  gray?: boolean
  className?: string
}) {
  const orange = gray ? '#9bb8b0' : '#f7bb71'
  return (
    <svg
      viewBox="0 0 144 120"
      className={className}
      aria-hidden="true"
      fill="none"
      stroke="#4a382e"
      strokeWidth="3"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <defs>
        <clipPath id={gray ? 'grayCat' : 'cat'}>
          <path d="M18 55Q12 31 19 8Q20 3 26 6L55 25Q72 22 89 25L115 6Q122 2 124 10Q130 34 125 56C143 91 119 111 95 114Q72 118 49 114C18 111 1 85 18 55Z" />
        </clipPath>
      </defs>
      <path
        d="M18 55Q12 31 19 8Q20 3 26 6L55 25Q72 22 89 25L115 6Q122 2 124 10Q130 34 125 56C143 91 119 111 95 114Q72 118 49 114C18 111 1 85 18 55Z"
        fill="#fff9ef"
      />
      <g clipPath={gray ? 'url(#grayCat)' : 'url(#cat)'} stroke="none">
        <path d="M7 53Q47 66 68 17L10 -3Z M140 57Q103 62 81 16L130 -3Z" fill={orange} />
        <path d="M28 19L42 29L27 37ZM115 19L102 29L117 37Z" fill="#da8e73" />
      </g>
      <path d="M18 55Q12 31 19 8Q20 3 26 6L55 25Q72 22 89 25L115 6Q122 2 124 10Q130 34 125 56C143 91 119 111 95 114Q72 118 49 114C18 111 1 85 18 55Z" />
      <path d="M59 31l-6 8m34-8 6 8" />
      <g fill="#4a382e">
        <ellipse cx="45" cy="68" rx="3" ry="5" />
        {wink ? (
          <path d="M91 70q6-10 13 0" fill="none" strokeWidth="4" />
        ) : (
          <ellipse cx="98" cy="68" rx="3" ry="5" />
        )}
        <path d="M67 73q5-2 10 0l-5 4Z" />
      </g>
      <path d="M72 77q-5 9-12 3m12-3q5 9 12 3M4 68l18 4M3 82l18-1m101-9 17-4m-16 13 18 1" />
      <g fill="#f9bd97" stroke="none">
        <ellipse cx="33" cy="79" rx="8" ry="4" />
        <ellipse cx="111" cy="79" rx="8" ry="4" />
      </g>
      <g fill="#fff9ef">
        <path d="M28 111C17 95 27 89 38 90S55 103 47 112Q41 118 28 111ZM116 111C127 95 117 89 106 90S89 103 97 112Q103 118 116 111Z" />
      </g>
      <path strokeWidth="1.8" d="M33 105l3 9m5-8 1 8m69-9-3 9m-5-8-1 8" />
    </svg>
  )
}
export function Laptop() {
  return (
    <svg viewBox="0 0 126 100" fill="none" aria-hidden="true" className="w-24 shrink-0">
      <ellipse cx="64" cy="87" rx="53" ry="6" fill="#ede7d4" />
      <g
        strokeLinejoin="round"
        strokeLinecap="round"
        stroke="#4a4a3c"
        strokeWidth="2.6"
        transform="rotate(-6 60 50)"
      >
        <rect x="26" y="16" width="79" height="60" rx="7" fill="#a6cbbd" />
        <rect x="32" y="22" width="67" height="47" rx="3" fill="#e4f4e9" />
        <path d="M17 74h97q-1 11-11 11H28Q18 85 17 74Z" fill="#fffbef" />
        <path d="M55 75h20" strokeWidth="5" />
        <path d="M66 59C62 55 49 49 51 40Q54 30 66 38Q77 30 80 40C83 49 70 56 66 59Z" fill="#f7b86c" />
      </g>
      <path
        d="M13 19q1 9 8 10-7 0-8 9-1-9-8-9 7-1 8-10Zm98 31q1 5 6 6-5 1-6 7-1-6-6-7 5-1 6-6"
        stroke="#d69b51"
        strokeWidth="2"
        fill="#fdd189"
      />
    </svg>
  )
}
export function SleepingCat() {
  return (
    <svg
      viewBox="0 0 160 74"
      className="w-32 mx-auto"
      fill="#fff8e9"
      stroke="#675144"
      strokeWidth="2.25"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M67 42C73 11 126 14 132 51Q138 68 117 68H69Z" fill="#f6bc78" />
      <path d="M96 22q4 6 3 12m10-11q6 4 5 11" stroke="#dc955b" strokeWidth="5" />
      <path d="M110 59q17-8 24-2c10 13-19 14-40 12H51q-8-11 19-16" />
      <path d="M24 46Q23 33 27 23L42 32Q55 29 65 32L78 22Q82 32 80 46C94 67 67 69 51 69Q10 71 24 46Z" />
      <path d="M26 43q-1-10 2-17l15 8q-7 10-17 9Zm41-9 10-9 2 18q-7 0-12-9" stroke="none" fill="#f7bd77" />
      <path d="M35 49q4 5 9 0m16 0q5 5 9 0m-19 4h4l-2 2zM20 53l10 2m53-2-9 2" />
      <path d="M21 69Q15 60 25 60T35 69ZM67 69Q65 60 74 60T83 69Z" />
      <path d="M12 26h8l-8 8h8M5 9h10L5 19h10" fill="none" stroke="#94aa9b" />
    </svg>
  )
}
