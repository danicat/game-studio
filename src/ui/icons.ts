/**
 * Copyright 2026 Daniela Petruzalek
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     https://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

/**
 * Bespoke 24x24, 1.75px-stroke monochrome vector icons for Game Studio.
 * Zero OS emojis are used anywhere in studio chrome, tooltips, modals, or toasts.
 */
function svg(body: string, cls = 'ui-icon'): string {
  return `<svg class="${cls}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${body}</svg>`;
}

/**
 * Brand logo matching assets/logo.svg (Cat-Verse =^.^= Cream Top-Left family stamp + MD-1 Mega Drive pastel pad).
 * Uses parameterized filter IDs so multiple instances on the page never collide.
 */
export function renderBrandLogoSvg(size = 20, idSuffix = 'hdr'): string {
  const haloId = `gs-sticker-halo-${idSuffix}`;
  return `<svg class="brand-logo-svg" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 128 128" width="${size}" height="${size}" fill="none" style="overflow:visible" aria-hidden="true">
  <defs>
    <filter id="${haloId}" x="-15%" y="-15%" width="130%" height="130%">
      <feMorphology in="SourceAlpha" operator="dilate" radius="4" result="expanded"/>
      <feFlood flood-color="#FFFBF5" result="haloColor"/>
      <feComposite in="haloColor" in2="expanded" operator="in" result="whiteRim"/>
      <feMerge>
        <feMergeNode in="whiteRim"/>
        <feMergeNode in="SourceGraphic"/>
      </feMerge>
    </filter>
  </defs>
  <g filter="url(#${haloId})">
    <g transform="translate(4, 10) scale(0.95)">
      <path d="M64 34 C82 34 106 38 112 58 C117 75 111 97 96 99 C86 100 81 88 73 85 C68 83 60 83 55 85 C47 88 42 100 32 99 C17 97 11 75 16 58 C22 38 46 34 64 34 Z" fill="none" stroke="var(--cv-sticker-edge, #4A355E)" stroke-width="6.4" stroke-linejoin="round"/>
      <path d="M64 34 C82 34 106 38 112 58 C117 75 111 97 96 99 C86 100 81 88 73 85 C68 83 60 83 55 85 C47 88 42 100 32 99 C17 97 11 75 16 58 C22 38 46 34 64 34 Z" fill="#C7D2FE" stroke="#4A355E" stroke-width="5.2" stroke-linejoin="round"/>
      <path d="M44 43 Q64 39 84 43" stroke="#FFFBF5" stroke-width="4.5" stroke-linecap="round"/>
      <circle cx="38" cy="65" r="14" fill="#FFFBF5" stroke="#4A355E" stroke-width="4"/>
      <path d="M35 56 H41 V62 H47 V68 H41 V74 H35 V68 H29 V62 H35 V56 Z" fill="#FDBA74" stroke="#4A355E" stroke-width="2.6" stroke-linejoin="round"/>
      <rect x="57" y="54" width="14" height="6.5" rx="3.25" fill="#FFFBF5" stroke="#4A355E" stroke-width="3"/>
      <circle cx="77" cy="73" r="6.2" fill="#FDA4AF" stroke="#4A355E" stroke-width="3.4"/>
      <circle cx="89" cy="65" r="6.2" fill="#FEF08A" stroke="#4A355E" stroke-width="3.4"/>
      <circle cx="101" cy="57" r="6.2" fill="#86EFAC" stroke="#4A355E" stroke-width="3.4"/>
    </g>
    <g transform="translate(9, 7) scale(0.9)">
      <path d="M6 19 L3 3 L17 11 C21 10 27 10 31 11 L45 3 L42 19 C45 22 46 26 46 30 C46 39 37 45 24 45 C11 45 2 39 2 30 C2 26 3 22 6 19 Z" fill="#FFFBF5" stroke="#4A355E" stroke-width="4.4" stroke-linejoin="round"/>
      <path d="M9 16 L8 9 L15 13 Z" fill="#FDA4AF"/>
      <path d="M39 16 L40 9 L33 13 Z" fill="#FDA4AF"/>
      <path d="M12.5 29 L16.5 24 L20.5 29" stroke="#4A355E" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round"/>
      <path d="M27.5 29 L31.5 24 L35.5 29" stroke="#4A355E" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round"/>
      <circle cx="24" cy="32.5" r="2.3" fill="#FDA4AF"/>
      <line x1="-2" y1="27" x2="6" y2="28" stroke="#4A355E" stroke-width="2.9" stroke-linecap="round"/>
      <line x1="-2" y1="33" x2="6" y2="33" stroke="#4A355E" stroke-width="2.9" stroke-linecap="round"/>
      <line x1="42" y1="28" x2="50" y2="27" stroke="#4A355E" stroke-width="2.9" stroke-linecap="round"/>
      <line x1="42" y1="33" x2="50" y2="33" stroke="#4A355E" stroke-width="2.9" stroke-linecap="round"/>
    </g>
  </g>
</svg>`;
}

export const ICONS = {
  play: svg('<path d="M7.5 5.5 18.5 12l-11 6.5V5.5Z"/>'),
  pause: svg('<rect x="6" y="5" width="4" height="14" rx="1"/><rect x="14" y="5" width="4" height="14" rx="1"/>'),
  rebuild: svg('<path d="M21 12a9 9 0 1 1-2.64-6.36"/><path d="M21 3v6h-6"/>'),
  volume: svg('<path d="M11 5 6 9H3v6h3l5 4V5Z"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/><path d="M18.5 5.5a9 9 0 0 1 0 13"/>'),
  volumeOff: svg('<path d="M11 5 6 9H3v6h3l5 4V5Z"/><path d="m22 9-6 6"/><path d="m16 9 6 6"/>'),
  terminal: svg('<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3"/><path d="M13 15h4"/>'),
  gamepad: svg('<rect x="2.5" y="7" width="19" height="11" rx="4.5"/><path d="M6.5 12.5h4"/><path d="M8.5 10.5v4"/><circle cx="15.5" cy="11.5" r="1" fill="currentColor" stroke="none"/><circle cx="17.5" cy="13.5" r="1" fill="currentColor" stroke="none"/>'),
  fullscreen: svg('<path d="M8 3H5a2 2 0 0 0-2 2v3"/><path d="M21 8V5a2 2 0 0 0-2-2h-3"/><path d="M3 16v3a2 2 0 0 0 2 2h3"/><path d="M16 21h3a2 2 0 0 0 2-2v-3"/>'),
  exitFullscreen: svg('<path d="M8 3v3a2 2 0 0 1-2 2H3"/><path d="M21 8h-3a2 2 0 0 1-2-2V3"/><path d="M3 16h3a2 2 0 0 1 2 2v3"/><path d="M16 21v-3a2 2 0 0 1 2-2h3"/>'),
  settings: svg('<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.01a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.01a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z"/>'),
  folder: svg('<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Z"/>'),
  folderUp: svg('<path d="M12 19V5"/><path d="m5 12 7-7 7 7"/>'),
  box: svg('<rect x="4" y="4" width="16" height="16" rx="2"/><circle cx="4" cy="4" r="1.4" fill="currentColor" stroke="none"/><circle cx="20" cy="20" r="1.4" fill="currentColor" stroke="none"/>'),
  arrow: svg('<path d="M5 19 19 5"/><path d="M10 5h9v9"/>'),
  pen: svg('<path d="M4 20h4l10.5-10.5a2.1 2.1 0 0 0-3-3L5 17v3Z"/><path d="m13.5 6.5 4 4"/>'),
  text: svg('<path d="M5 6V4h14v2"/><path d="M12 4v16"/><path d="M9 20h6"/>'),
  undo: svg('<path d="M9 14 4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 0 11H11"/>'),
  redo: svg('<path d="m15 14 5-5-5-5"/><path d="M20 9H9.5a5.5 5.5 0 0 0 0 11H13"/>'),
  clear: svg('<path d="M3 6h18"/><path d="M8 6V4h8v2"/><path d="M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"/><path d="M10 11v6"/><path d="M14 11v6"/>'),
  stepBack: svg('<path d="M6 5v14"/><path d="M18 5 9 12l9 7V5Z"/>'),
  stepFwd: svg('<path d="M18 5v14"/><path d="M6 5l9 7-9 7V5Z"/>'),
  frameCap: svg('<path d="M4 8V6a2 2 0 0 1 2-2h2"/><path d="M20 8V6a2 2 0 0 0-2-2h-2"/><path d="M4 16v2a2 2 0 0 0 2 2h2"/><path d="M20 16v2a2 2 0 0 1-2 2h-2"/><circle cx="12" cy="12" r="3"/>'),
  dvrClip: svg('<rect x="3" y="5" width="18" height="14" rx="2"/><path d="m10 9 5 3-5 3V9Z"/>'),
  attach: svg('<path d="m21.44 11.05-8.49 8.49a5.5 5.5 0 0 1-7.78-7.78l8.49-8.49a3.5 3.5 0 1 1 4.95 4.95l-8.49 8.49a1.5 1.5 0 0 1-2.12-2.12l7.78-7.78"/>'),
  sendUp: svg('<path d="M12 19V5"/><path d="m6 11 6-6 6 6"/>'),
  download: svg('<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m7 10 5 5 5-5"/><path d="M12 15V3"/>'),
  alert: svg('<path d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z"/><path d="M12 9v4"/><path d="M12 17h.01"/>'),
  check: svg('<path d="M20 6 9 17l-5-5"/>'),
  info: svg('<circle cx="12" cy="12" r="9"/><path d="M12 16v-4"/><path d="M12 8h.01"/>'),
  close: svg('<path d="M18 6 6 18"/><path d="m6 6 12 12"/>'),
  chevronRight: svg('<path d="m9 6 6 6-6 6"/>'),
  chevronUp: svg('<path d="m18 15-6-6-6 6"/>'),
  chevronDown: svg('<path d="m6 9 6 6 6-6"/>'),
  chevronLeft: svg('<path d="m15 18-6-6 6-6"/>'),
  sprites: svg('<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><path d="m15 15 5 3-5 3v-6Z"/>'),
  grid: svg('<rect x="3" y="3" width="18" height="18" rx="2"/><path d="M3 9h18"/><path d="M3 15h18"/><path d="M9 3v18"/><path d="M15 3v18"/>'),
  onion: svg('<circle cx="9.5" cy="12" r="5.5" stroke-dasharray="2.5 2"/><circle cx="14.5" cy="12" r="5.5"/>'),
  flipX: svg('<path d="M12 4v16"/><path d="m8 8-4 4 4 4V8Z"/><path d="m16 8 4 4-4 4V8Z"/>'),
  plus: svg('<path d="M12 5v14"/><path d="M5 12h14"/>'),
  save: svg('<path d="M19 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h11l5 5v11a2 2 0 0 1-2 2Z"/><path d="M17 21v-8H7v8"/><path d="M7 3v5h8"/>'),
  gitBranch: svg('<line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/>'),
  compare: svg('<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M12 4v16"/><path d="M7.5 12h2"/><path d="M14.5 12h2"/>'),
  scissors: svg('<circle cx="6" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M20 4 8.12 15.88"/><path d="M14.47 14.48 20 20"/><path d="M8.12 8.12 12 12"/>'),
  image: svg('<rect x="3" y="4" width="18" height="16" rx="2"/><circle cx="8.5" cy="9.5" r="1.5"/><path d="m21 15-5-5L5 20"/>'),
  wand: svg('<path d="M15 4V2"/><path d="M15 16v-2"/><path d="M8 9h2"/><path d="M20 9h2"/><path d="M17.8 11.8 19 13"/><path d="M15 9h.01"/><path d="M17.8 6.2 19 5"/><path d="m3 21 9-9"/><path d="M12.2 6.2 11 5"/>'),
  layers: svg('<path d="m12 3 9 4.5-9 4.5-9-4.5L12 3Z"/><path d="m3 12 9 4.5 9-4.5"/><path d="m3 16.5 9 4.5 9-4.5"/>'),
  camera: svg('<path d="M14.5 4h-5L7.5 6.5H5a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-9a2 2 0 0 0-2-2h-2.5L14.5 4Z"/><circle cx="12" cy="12.5" r="3.25"/>'),
  record: svg('<circle cx="12" cy="12" r="8"/><circle cx="12" cy="12" r="3.5" fill="currentColor" stroke="none"/>'),
  annotate: svg('<path d="M12 4H6a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-6"/><path d="M18.5 2.5a2.12 2.12 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5Z"/>'),
  sun: svg('<circle cx="12" cy="12" r="4"/><path d="M12 2v2"/><path d="M12 20v2"/><path d="m4.93 4.93 1.41 1.41"/><path d="m17.66 17.66 1.41 1.41"/><path d="M2 12h2"/><path d="M20 12h2"/><path d="m6.34 17.66-1.41 1.41"/><path d="m19.07 4.93-1.41 1.41"/>'),
  moon: svg('<path d="M20.5 14.5A8.5 8.5 0 1 1 9.5 3.5a6.5 6.5 0 0 0 11 11Z"/>'),
  checker: svg('<rect x="3" y="3" width="18" height="18" rx="2"/><rect x="3" y="3" width="6" height="6" fill="currentColor" stroke="none" opacity="0.35"/><rect x="15" y="3" width="6" height="6" fill="currentColor" stroke="none" opacity="0.35"/><rect x="9" y="9" width="6" height="6" fill="currentColor" stroke="none" opacity="0.35"/><rect x="3" y="15" width="6" height="6" fill="currentColor" stroke="none" opacity="0.35"/><rect x="15" y="15" width="6" height="6" fill="currentColor" stroke="none" opacity="0.35"/>'),
  autoSurface: svg('<circle cx="12" cy="12" r="8"/><path d="M12 4a8 8 0 0 0 0 16V4Z" fill="currentColor" stroke="none" opacity="0.8"/>'),
  upload: svg('<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><path d="m17 8-5-5-5 5"/><path d="M12 3v12"/>'),
  sliders: svg('<path d="M4 21v-7"/><path d="M4 10V3"/><path d="M12 21v-9"/><path d="M12 8V3"/><path d="M20 21v-5"/><path d="M20 12V3"/><path d="M2 14h4"/><path d="M10 8h4"/><path d="M18 16h4"/>'),
  stop: svg('<rect x="6" y="6" width="12" height="12" rx="2"/>'),
  packageBox: svg('<path d="M12 3 4 7.5v9L12 21l8-4.5v-9L12 3Z"/><path d="m4 7.5 8 4.5 8-4.5"/><path d="M12 12v9"/>'),
  link: svg('<path d="M10 13a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 11a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>'),
  copy: svg('<rect x="9" y="9" width="13" height="13" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>'),
  externalLink: svg('<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>'),
  spinner: svg('<path d="M21 12a9 9 0 1 1-6.22-8.56"/>', 'ui-icon ui-icon-spin'),
} as const;
