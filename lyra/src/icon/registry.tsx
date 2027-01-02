// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/icon/registry.css";

import { deep } from "@synnaxlabs/x";
import { cloneElement, type FC } from "react";
import {
  AiFillDelete,
  AiFillFolder,
  AiFillGithub,
  AiFillLinkedin,
  AiFillWarning,
  AiOutlineBorder,
  AiOutlineCheck,
  AiOutlineClose,
  AiOutlineMinus,
  AiOutlineSync,
} from "react-icons/ai";
import {
  BiCollapseAlt,
  BiExpandAlt,
  BiLinkExternal,
  BiRename,
  BiSolidComponent,
} from "react-icons/bi";
import {
  BsBorderWidth,
  BsBox,
  BsFillInfoSquareFill,
  BsLightbulbFill,
  BsShift,
} from "react-icons/bs";
import {
  FaAlignCenter,
  FaAlignLeft,
  FaAlignRight,
  FaApple,
  FaAws,
  FaBezierCurve,
  FaCreativeCommonsZero,
  FaDocker,
  FaLinux,
  FaMicrophone,
  FaRegStar,
  FaSalesforce,
  FaStar,
  FaStream,
  FaWindows,
} from "react-icons/fa";
import { FaCheck, FaHelmetSafety, FaPlus, FaXmark } from "react-icons/fa6";
import { FiTable } from "react-icons/fi";
import { GiHamburgerMenu } from "react-icons/gi";
import { GoNumber } from "react-icons/go";
import { GrAttachment, GrDrag, GrPan, GrRotateRight } from "react-icons/gr";
import { HiCursorClick, HiLightningBolt } from "react-icons/hi";
import { HiSquare2Stack, HiSquare3Stack3D } from "react-icons/hi2";
import {
  IoIosArrowRoundForward,
  IoMdColorFill,
  IoMdHeart,
  IoMdRefresh,
} from "react-icons/io";
import {
  IoBookSharp,
  IoCopy,
  IoNotifications,
  IoNotificationsOff,
  IoShapes,
  IoTerminal,
  IoTerminalOutline,
  IoTime,
} from "react-icons/io5";
import {
  LuBadgeCheck,
  LuBringToFront,
  LuChartColumn,
  LuChartNoAxesGantt,
  LuCircle,
  LuCopy,
  LuEthernetPort,
  LuFile,
  LuFileBadge,
  LuFolder,
  LuGlobe,
  LuGroup,
  LuImage,
  LuInfo,
  LuKeyRound,
  LuLock,
  LuLockOpen,
  LuPentagon,
  LuPipette,
  LuSlash,
  LuSpline,
  LuSquare,
  LuSquareAsterisk,
  LuSquareFunction,
  LuType,
  LuUngroup,
  LuWaypoints,
} from "react-icons/lu";
import {
  MdAccessTime,
  MdAcUnit,
  MdAlignHorizontalCenter,
  MdAlignHorizontalLeft,
  MdAlignHorizontalRight,
  MdAlignVerticalBottom,
  MdAlignVerticalCenter,
  MdAlignVerticalTop,
  MdAlternateEmail,
  MdAreaChart,
  MdArrowOutward,
  MdAutoAwesome,
  MdBlurLinear,
  MdBook,
  MdBorderColor,
  MdCalculate,
  MdCalendarToday,
  MdCode,
  MdComment,
  MdCommit,
  MdComputer,
  MdContentCut,
  MdContentPaste,
  MdContrast,
  MdCrop,
  MdDarkMode,
  MdDataArray,
  MdDataObject,
  MdEdit,
  MdEditOff,
  MdError,
  MdFeedback,
  MdFiberManualRecord,
  MdFilterCenterFocus,
  MdHardware,
  MdHorizontalDistribute,
  MdHttp,
  MdInsights,
  MdKeyboardAlt,
  MdKeyboardArrowDown,
  MdKeyboardArrowLeft,
  MdKeyboardArrowRight,
  MdKeyboardArrowUp,
  MdKeyboardBackspace,
  MdKeyboardCapslock,
  MdKeyboardCommandKey,
  MdKeyboardControlKey,
  MdKeyboardHide,
  MdKeyboardOptionKey,
  MdKeyboardReturn,
  MdKeyboardTab,
  MdLabel,
  MdLightMode,
  MdLink,
  MdLogout,
  MdMoreVert,
  MdNewReleases,
  MdOpacity,
  MdOutlineControlCamera,
  MdOutlineDeviceHub,
  MdOutlineExplore,
  MdOutlineFilterList,
  MdOutlineLinearScale,
  MdOutlineMap,
  MdOutlineMotionPhotosOff,
  MdOutlineMotionPhotosOn,
  MdOutlineOpenInNew,
  MdOutlineScience,
  MdOutlineTableRows,
  MdOutlineTimelapse,
  MdOutlineVisibility,
  MdOutlineVisibilityOff,
  MdOutlineWebAsset,
  MdPause,
  MdPeople,
  MdPerson,
  MdPlayArrow,
  MdPolicy,
  MdQuestionMark,
  MdRedo,
  MdReplay,
  MdRocketLaunch,
  MdRotate90DegreesCcw,
  MdRotate90DegreesCw,
  MdRotateLeft,
  MdRotateRight,
  MdSaveAlt,
  MdScience,
  MdSensors,
  MdSettingsEthernet,
  MdSettingsInputSvideo,
  MdShield,
  MdSquare,
  MdSquareFoot,
  MdStop,
  MdTextFields,
  MdTypeSpecimen,
  MdUndo,
  MdVerticalDistribute,
  MdVideocam,
  MdWidgets,
  MdWorkspacesFilled,
} from "react-icons/md";
import {
  PiBinary,
  PiBooks,
  PiCaretDown,
  PiCaretLeft,
  PiCaretRight,
  PiCaretUpBold,
  PiDownloadSimple,
  PiFileArrowDown,
  PiFileCsv,
  PiMagnifyingGlassBold,
  PiSelectionPlusBold,
  PiSlidersHorizontalBold,
  PiSwatches,
  PiTextAa,
  PiTreeStructureBold,
  PiTreeViewBold,
  PiUploadSimple,
  PiWaveformBold,
  PiWaveSawtoothBold,
  PiWaveSineBold,
  PiWaveSquareBold,
  PiWaveTriangleBold,
} from "react-icons/pi";
import {
  RiDashboardFill,
  RiMergeCellsHorizontal,
  RiProgress1Line,
  RiProgress4Line,
  RiProgress8Line,
  RiSettings3Fill,
  RiSplitCellsHorizontal,
} from "react-icons/ri";
import { RxComponentBoolean, RxReset } from "react-icons/rx";
import {
  SiApachekafka,
  SiAuth0,
  SiAuthelia,
  SiAuthentik,
  SiCloudflare,
  SiCplusplus,
  SiFusionauth,
  SiGitea,
  SiGitlab,
  SiKeycloak,
  SiMqtt,
  SiNodedotjs,
  SiNpm,
  SiOkta,
  SiOpenid,
  SiOry,
  SiPagerduty,
  SiPnpm,
  SiPython,
  SiRockwellautomation,
  SiTypescript,
  SiYarn,
} from "react-icons/si";
import {
  TbAngle,
  TbArrowAutofitWidth,
  TbArrowBarToDown,
  TbArrowBarToUp,
  TbArrowDown,
  TbArrowLeft,
  TbArrowRight,
  TbArrowsSplit,
  TbArrowUp,
  TbBaselineDensitySmall,
  TbBorderBottom,
  TbBorderCornerSquare,
  TbBorderHorizontal,
  TbBorderLeft,
  TbBorderNone,
  TbBorderOuter,
  TbBorderRight,
  TbBorderSides,
  TbBorderTop,
  TbBorderVertical,
  TbBoxAlignTopLeft,
  TbBoxModel2,
  TbChartArcs,
  TbCircleDashed,
  TbCircleLetterVFilled,
  TbColumnInsertLeft,
  TbColumnInsertRight,
  TbColumnRemove,
  TbDatabase,
  TbDatabaseOff,
  TbDecimal,
  TbEraser,
  TbFileDigit,
  TbFingerprint,
  TbFlipHorizontal,
  TbFlipVertical,
  TbFreezeColumn,
  TbFreezeRow,
  TbLayoutSidebar,
  TbLetterE,
  TbLivePhoto,
  TbMagnet,
  TbMathFunction,
  TbPlugConnected,
  TbPlugConnectedX,
  TbRadarFilled,
  TbRowInsertBottom,
  TbRowInsertTop,
  TbRowRemove,
  TbRuler2,
  TbShape,
  TbSpacingHorizontal,
  TbSpacingVertical,
  TbStack2,
  TbStack2Filled,
  TbStrokeStraight,
  TbTopologyBus,
  TbVariable,
} from "react-icons/tb";
import {
  VscChromeRestore,
  VscSplitHorizontal,
  VscSplitVertical,
  VscSymbolConstant,
  VscSymbolEnum,
  VscSymbolString,
} from "react-icons/vsc";

import { CSS } from "@/css";
import { Bridge } from "@/icon/Bridge";
import { withBrandColor } from "@/icon/Colored";
import { Device } from "@/icon/Device";
import { EtherCAT } from "@/icon/EtherCAT";
import { Fitting } from "@/icon/Fitting";
import { FreezeColOff, FreezeRowOff } from "@/icon/Freeze";
import {
  createFromPath,
  type IconProps,
  type ReactElement,
  wrapSVGIcon,
} from "@/icon/Icon";
import {
  Duo,
  Google,
  JumpCloud,
  Microsoft,
  OneLogin,
  PingIdentity,
  Zitadel,
} from "@/icon/Identity";
import { LabJack } from "@/icon/LabJack";
import { Modbus } from "@/icon/Modbus";
import { New } from "@/icon/New";
import { NI } from "@/icon/NI";
import { OPCUA } from "@/icon/OPCUA";
import { Process } from "@/icon/Process";
import { Pump } from "@/icon/Pump";
import { Rack } from "@/icon/Rack";
import { Sift } from "@/icon/Sift";
import { Units } from "@/icon/Units";
import { Valve } from "@/icon/Valve";

export const Pause = wrapSVGIcon(MdPause, "pause");
export const Play = wrapSVGIcon(MdPlayArrow, "play");
export const Replay = wrapSVGIcon(MdReplay, "replay");
export const Stop = wrapSVGIcon(MdStop, "stop");
export const Circle = wrapSVGIcon(MdFiberManualRecord, "circle");
// A circle that fills its box, so its edges are the box's edges.
export const Dot = wrapSVGIcon(
  ({ color, size, style, ...rest }) => (
    <svg
      viewBox="0 0 2 2"
      fill="currentColor"
      xmlns="http://www.w3.org/2000/svg"
      width={size}
      height={size}
      color={color}
      style={{ color, ...style }}
      {...rest}
    >
      <circle cx="1" cy="1" r="1" />
    </svg>
  ),
  "dot",
);
export const Square = wrapSVGIcon(MdSquare, "square");
export const Edit = wrapSVGIcon(MdEdit, "edit");
export const EditOff = wrapSVGIcon(MdEditOff, "edit-off");
export const Add = wrapSVGIcon(FaPlus, "add");
export const Subtract = wrapSVGIcon(AiOutlineMinus, "subtract");
export const Copy = wrapSVGIcon(IoCopy, "copy");
export const Eyedropper = wrapSVGIcon(LuPipette, "eyedropper");
export const Opacity = wrapSVGIcon(MdOpacity, "opacity");
export const Cut = wrapSVGIcon(MdContentCut, "cut");
export const Paste = wrapSVGIcon(MdContentPaste, "paste");
export const Crop = wrapSVGIcon(MdCrop, "crop");
export const Undo = wrapSVGIcon(MdUndo, "undo");
export const Redo = wrapSVGIcon(MdRedo, "redo");
export const Close = wrapSVGIcon(FaXmark, "close");
export const CloseThin = wrapSVGIcon(AiOutlineClose, "close-thin");
export const CloseTab = createFromPath(
  "close-tab",
  "M4 4H20C21.38 4 22.5 5.12 22.5 6.5V17.5C22.5 18.88 21.38 20 20 20H4C2.62 20 1.5 18.88 1.5 17.5V6.5C1.5 5.12 2.62 4 4 4ZM11.62 9.48 14.13 12 11.62 14.52 13.38 16.28 15.9 13.77 18.42 16.28 20.18 14.52 17.67 12 20.18 9.48 18.42 7.72 15.9 10.23 13.38 7.72ZM5 10.8C4.78 10.8 4.6 10.98 4.6 11.2V12.8C4.6 13.02 4.78 13.2 5 13.2H9.4C9.62 13.2 9.8 13.02 9.8 12.8V11.2C9.8 10.98 9.62 10.8 9.4 10.8Z",
);
export const CloseWindow = createFromPath(
  "close-window",
  "M3.5 3.5H20.5C21.33 3.5 22 4.17 22 5V19C22 19.83 21.33 20.5 20.5 20.5H3.5C2.67 20.5 2 19.83 2 19V5C2 4.17 2.67 3.5 3.5 3.5ZM4 8.6V18C4 18.28 4.22 18.5 4.5 18.5H19.5C19.78 18.5 20 18.28 20 18V8.6ZM8.16 12.04 9.64 10.56 12 12.92 14.36 10.56 15.84 12.04 13.48 14.4 15.84 16.76 14.36 18.24 12 15.88 9.64 18.24 8.16 16.76 10.52 14.4Z",
);
export const Info = wrapSVGIcon(BsFillInfoSquareFill, "info");
export const Warning = wrapSVGIcon(AiFillWarning, "warning");
export const Check = wrapSVGIcon(AiOutlineCheck, "check");
export const Refresh = wrapSVGIcon(IoMdRefresh, "refresh");
export const View = wrapSVGIcon(TbStack2Filled, "view");
export const Delete = Object.assign(wrapSVGIcon(AiFillDelete, "delete"), {
  Row: wrapSVGIcon(TbRowRemove, "delete-row"),
  Col: wrapSVGIcon(TbColumnRemove, "delete-col"),
});
export const Eraser = wrapSVGIcon(TbEraser, "eraser");
export const Time = wrapSVGIcon(IoTime, "time");
export const TimeOutline = wrapSVGIcon(MdAccessTime, "time-outline");
export const Acquire = wrapSVGIcon(FaStream, "acquire");
export const Analyze = wrapSVGIcon(FaBezierCurve, "analyze");
export const Concepts = wrapSVGIcon(BsLightbulbFill, "concepts");
export const Visualize = wrapSVGIcon(MdAreaChart, "visualize");
// A dot chart: four columns of dots, 2, 4, 1, and 3 high.
export const Visualization = createFromPath(
  "visualization",
  "M2.6,19.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM2.6,14.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM7.6,19.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM7.6,14.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM7.6,9.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM7.6,4.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM12.6,19.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM17.6,19.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM17.6,14.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0zM17.6,9.5a1.9,1.9 0 1 0 3.8,0a1.9,1.9 0 1 0 -3.8,0z",
);
export const Panel = wrapSVGIcon(HiSquare2Stack, "panel");
export const LinePlot = wrapSVGIcon(MdAreaChart, "line-plot");
export const Expand = wrapSVGIcon(BiExpandAlt, "expand");
export const Collapse = wrapSVGIcon(BiCollapseAlt, "collapse");
export const Core = wrapSVGIcon(HiSquare3Stack3D, "core");
export const Component = wrapSVGIcon(BiSolidComponent, "component");
// Binary counter-rotation: a bright and a dim star orbiting the center in
// opposite directions at different periods, so their passes drift.
export const Loading = wrapSVGIcon(
  (props) => (
    <svg
      viewBox="0 0 24 24"
      fill="currentColor"
      xmlns="http://www.w3.org/2000/svg"
      {...props}
    >
      <g className={CSS.BE("loading", "orbit")}>
        <circle cx="3.6" cy="12" r="2.4" />
      </g>
      <g
        className={CSS.cls(
          CSS.BE("loading", "orbit"),
          CSS.BEM("loading", "orbit", "reverse"),
        )}
      >
        <circle cx="20.4" cy="12" r="1.8" opacity="0.65" />
      </g>
    </svg>
  ),
  "loading",
);
export const Schematic = wrapSVGIcon(IoShapes, "schematic");
export const Caret = {
  Right: wrapSVGIcon(PiCaretRight, "caret-right"),
  Bottom: wrapSVGIcon(PiCaretDown, "caret-bottom"),
  Left: wrapSVGIcon(PiCaretLeft, "caret-left"),
  Up: wrapSVGIcon(PiCaretUpBold, "caret-up"),
  Top: wrapSVGIcon(PiCaretUpBold, "caret-top"),
  Down: wrapSVGIcon(PiCaretDown, "caret-down"),
};
export const Settings = wrapSVGIcon(RiSettings3Fill, "settings");
export const Reference = wrapSVGIcon(IoBookSharp, "reference");
export const Bolt = wrapSVGIcon(HiLightningBolt, "bolt");
export const Import = wrapSVGIcon(PiUploadSimple, "import");
export const Export = wrapSVGIcon(PiDownloadSimple, "export");
export const Download = wrapSVGIcon(PiDownloadSimple, "download");
export const DownloadData = wrapSVGIcon(PiFileArrowDown, "download-data");
export const Range = wrapSVGIcon(MdOutlineTimelapse, "range");
export const Redline = wrapSVGIcon(TbBaselineDensitySmall, "redline");
export const Node = wrapSVGIcon(MdOutlineDeviceHub, "node");
export const Channel = wrapSVGIcon(MdSensors, "channel");
export const Widgets = wrapSVGIcon(MdWidgets, "widgets");
export const Rocket = wrapSVGIcon(MdRocketLaunch, "rocket");
export const Flask = wrapSVGIcon(MdScience, "flask");
export const Snowflake = wrapSVGIcon(MdAcUnit, "snowflake");
export const Resources = wrapSVGIcon(AiFillFolder, "resources");
export const Group = wrapSVGIcon(AiFillFolder, "group");
export const Ungroup = wrapSVGIcon(LuUngroup, "ungroup");
export const Lock = wrapSVGIcon(LuLock, "lock");
export const Unlock = wrapSVGIcon(LuLockOpen, "unlock");
export const License = wrapSVGIcon(LuBadgeCheck, "license");
export const UsageData = wrapSVGIcon(LuChartColumn, "usage-data");
export const Secret = wrapSVGIcon(LuSquareAsterisk, "secret");
export const APIKey = wrapSVGIcon(LuKeyRound, "api-key");
export const About = wrapSVGIcon(LuInfo, "about");
export const Certificate = wrapSVGIcon(LuFileBadge, "certificate");
export const File = wrapSVGIcon(LuFile, "file");
export const Folder = wrapSVGIcon(LuFolder, "folder");
export const Project = wrapSVGIcon(MdWorkspacesFilled, "project");
export const Box = wrapSVGIcon(AiOutlineBorder, "box");
export const Boxes = wrapSVGIcon(VscChromeRestore, "boxes");
export const Python = wrapSVGIcon(SiPython, "python");
export const TypeScript = wrapSVGIcon(SiTypescript, "typescript");
export const NodeJS = wrapSVGIcon(SiNodedotjs, "nodejs");
export const Browser = wrapSVGIcon(LuGlobe, "browser");
export const CPlusPlus = wrapSVGIcon(SiCplusplus, "cplusplus");
export const NPM = wrapSVGIcon(SiNpm, "npm");
export const PNPM = wrapSVGIcon(SiPnpm, "pnpm");
export const Yarn = wrapSVGIcon(SiYarn, "yarn");
export const QuestionMark = wrapSVGIcon(MdQuestionMark, "question-mark");
export const Code = wrapSVGIcon(MdCode, "code");
export const Menu = wrapSVGIcon(GiHamburgerMenu, "menu");
export const Sidebar = wrapSVGIcon(TbLayoutSidebar, "sidebar");
// Each color is the one the brand draws its logo in on that theme's background. Where a
// brand gives no dark color, the dark one is its light color lifted to 4:1 contrast.
export const Logo = {
  Apple: wrapSVGIcon(FaApple, "logo-apple"),
  Auth0: wrapSVGIcon(SiAuth0, "logo-auth0"),
  Authelia: withBrandColor(wrapSVGIcon(SiAuthelia, "logo-authelia"), {
    light: "#3F51B4",
    dark: "#6D86EE",
  }),
  Authentik: withBrandColor(wrapSVGIcon(SiAuthentik, "logo-authentik"), {
    light: "#FD4B2D",
  }),
  AWS: withBrandColor(wrapSVGIcon(FaAws, "logo-aws"), "#FF9900"),
  Cloudflare: withBrandColor(wrapSVGIcon(SiCloudflare, "logo-cloudflare"), "#F38020"),
  Docker: wrapSVGIcon(FaDocker, "logo-docker"),
  Duo: withBrandColor(Duo, "#74BF4B"),
  FusionAuth: withBrandColor(wrapSVGIcon(SiFusionauth, "logo-fusionauth"), "#F58320"),
  Gitea: withBrandColor(wrapSVGIcon(SiGitea, "logo-gitea"), "#609926"),
  Github: wrapSVGIcon(AiFillGithub, "logo-github"),
  GitLab: withBrandColor(wrapSVGIcon(SiGitlab, "logo-gitlab"), "#E24329"),
  Google,
  JumpCloud: withBrandColor(JumpCloud, { light: "#002B49" }),
  Keycloak: withBrandColor(wrapSVGIcon(SiKeycloak, "logo-keycloak"), {
    light: "#00B8E3",
  }),
  LabJack,
  LinkedIn: wrapSVGIcon(AiFillLinkedin, "logo-linkedin"),
  Linux: wrapSVGIcon(FaLinux, "logo-linux"),
  Microsoft,
  Modbus,
  MQTT: wrapSVGIcon(SiMqtt, "logo-mqtt"),
  NI,
  Okta: wrapSVGIcon(SiOkta, "logo-okta"),
  OneLogin,
  OpenID: withBrandColor(wrapSVGIcon(SiOpenid, "logo-openid"), { light: "#F7931E" }),
  Ory: wrapSVGIcon(SiOry, "logo-ory"),
  OPCUA,
  PagerDuty: wrapSVGIcon(SiPagerduty, "logo-pagerduty"),
  PingIdentity: withBrandColor(PingIdentity, { light: "#D20E0F", dark: "#F84337" }),
  Rockwell: wrapSVGIcon(SiRockwellautomation, "logo-rockwell"),
  Salesforce: withBrandColor(wrapSVGIcon(FaSalesforce, "logo-salesforce"), "#00B3FF"),
  Sift,
  Windows: wrapSVGIcon(FaWindows, "logo-windows"),
  EtherCAT,
  Zitadel: withBrandColor(Zitadel, "#FF8F00"),
  // Crops the view box to the mark, which fills only a thin strip of the original.
  HTTP: wrapSVGIcon((props) => <MdHttp {...props} viewBox="1 9 22 6" />, "logo-http"),
  Kafka: wrapSVGIcon(SiApachekafka, "logo-kafka"),
};
export const Arrow = {
  Right: wrapSVGIcon(TbArrowRight, "arrow-right"),
  Down: wrapSVGIcon(TbArrowDown, "arrow-down"),
  Bottom: wrapSVGIcon(TbArrowDown, "arrow-bottom"),
  Up: wrapSVGIcon(TbArrowUp, "arrow-up"),
  Left: wrapSVGIcon(TbArrowLeft, "arrow-left"),
  Top: wrapSVGIcon(TbArrowUp, "arrow-top"),
};
export const Keyboard = {
  Command: wrapSVGIcon(MdKeyboardCommandKey, "keyboard-command"),
  Windows: wrapSVGIcon(FaWindows, "keyboard-windows"),
  Tab: wrapSVGIcon(MdKeyboardTab, "keyboard-tab"),
  Return: wrapSVGIcon(MdKeyboardReturn, "keyboard-return"),
  Backspace: wrapSVGIcon(MdKeyboardBackspace, "keyboard-backspace"),
  Capslock: wrapSVGIcon(MdKeyboardCapslock, "keyboard-capslock"),
  Hide: wrapSVGIcon(MdKeyboardHide, "keyboard-hide"),
  Control: wrapSVGIcon(MdKeyboardControlKey, "keyboard-control"),
  Arrow: {
    Up: wrapSVGIcon(MdKeyboardArrowUp, "keyboard-arrow-up"),
    Down: wrapSVGIcon(MdKeyboardArrowDown, "keyboard-arrow-down"),
    Left: wrapSVGIcon(MdKeyboardArrowLeft, "keyboard-arrow-left"),
    Right: wrapSVGIcon(MdKeyboardArrowRight, "keyboard-arrow-right"),
  },
  Alt: wrapSVGIcon(MdKeyboardAlt, "keyboard-alt"),
  Option: wrapSVGIcon(MdKeyboardOptionKey, "keyboard-option"),
  Shift: wrapSVGIcon(BsShift, "keyboard-shift"),
};
export const Tooltip = wrapSVGIcon(MdInsights, "tooltip");
export const Snap = wrapSVGIcon(TbMagnet, "snap");
export const Corner = wrapSVGIcon(TbBorderCornerSquare, "corner");
export const Handles = wrapSVGIcon(TbShape, "handles");
export const Annotate = wrapSVGIcon(MdLabel, "annotate");
export const Zoom = wrapSVGIcon(PiMagnifyingGlassBold, "zoom");
export const ZoomIn = createFromPath(
  "zoom-in",
  "M19 10.5C19 12.41 18.37 14.18 17.3 15.6L22.25 20.55L20.55 22.25L15.6 17.3C14.18 18.37 12.41 19 10.5 19C5.81 19 2 15.19 2 10.5C2 5.81 5.81 2 10.5 2C15.19 2 19 5.81 19 10.5ZM17 10.5C17 6.91 14.09 4 10.5 4C6.91 4 4 6.91 4 10.5C4 14.09 6.91 17 10.5 17C14.09 17 17 14.09 17 10.5ZM9.9 6.8H11.1C11.32 6.8 11.5 6.98 11.5 7.2V9.5H13.8C14.02 9.5 14.2 9.68 14.2 9.9V11.1C14.2 11.32 14.02 11.5 13.8 11.5H11.5V13.8C11.5 14.02 11.32 14.2 11.1 14.2H9.9C9.68 14.2 9.5 14.02 9.5 13.8V11.5H7.2C6.98 11.5 6.8 11.32 6.8 11.1V9.9C6.8 9.68 6.98 9.5 7.2 9.5H9.5V7.2C9.5 6.98 9.68 6.8 9.9 6.8Z",
);
export const ZoomOut = createFromPath(
  "zoom-out",
  "M19 10.5C19 12.41 18.37 14.18 17.3 15.6L22.25 20.55L20.55 22.25L15.6 17.3C14.18 18.37 12.41 19 10.5 19C5.81 19 2 15.19 2 10.5C2 5.81 5.81 2 10.5 2C15.19 2 19 5.81 19 10.5ZM17 10.5C17 6.91 14.09 4 10.5 4C6.91 4 4 6.91 4 10.5C4 14.09 6.91 17 10.5 17C14.09 17 17 14.09 17 10.5ZM7.2 9.5H13.8C14.02 9.5 14.2 9.68 14.2 9.9V11.1C14.2 11.32 14.02 11.5 13.8 11.5H7.2C6.98 11.5 6.8 11.32 6.8 11.1V9.9C6.8 9.68 6.98 9.5 7.2 9.5Z",
);
export const ZoomToSelection = createFromPath(
  "zoom-to-selection",
  "M8 7H16C16.55 7 17 7.45 17 8V16C17 16.55 16.55 17 16 17H8C7.45 17 7 16.55 7 16V8C7 7.45 7.45 7 8 7ZM3.5 2H7.5V4H4.5C4.22 4 4 4.22 4 4.5V7.5H2V3.5C2 2.67 2.67 2 3.5 2ZM22 7.5H20V4.5C20 4.22 19.78 4 19.5 4H16.5V2H20.5C21.33 2 22 2.67 22 3.5ZM4 16.5V19.5C4 19.78 4.22 20 4.5 20H7.5V22H3.5C2.67 22 2 21.33 2 20.5V16.5ZM16.5 20H19.5C19.78 20 20 19.78 20 19.5V16.5H22V20.5C22 21.33 21.33 22 20.5 22H16.5Z",
);
export const Selection = wrapSVGIcon(PiSelectionPlusBold, "selection");
export const ClearSelection = createFromPath(
  "clear-selection",
  "M6.86 8.34 8.34 6.86 12 10.52 15.66 6.86 17.14 8.34 13.48 12 17.14 15.66 15.66 17.14 12 13.48 8.34 17.14 6.86 15.66 10.52 12ZM3.5 2H7.5V4H4.5C4.22 4 4 4.22 4 4.5V7.5H2V3.5C2 2.67 2.67 2 3.5 2ZM22 7.5H20V4.5C20 4.22 19.78 4 19.5 4H16.5V2H20.5C21.33 2 22 2.67 22 3.5ZM4 16.5V19.5C4 19.78 4.22 20 4.5 20H7.5V22H3.5C2.67 22 2 21.33 2 20.5V16.5ZM16.5 20H19.5C19.78 20 20 19.78 20 19.5V16.5H22V20.5C22 21.33 21.33 22 20.5 22H16.5Z",
);
export const Pan = wrapSVGIcon(GrPan, "pan");
export const Rule = wrapSVGIcon(MdSquareFoot, "rule");
export const User = wrapSVGIcon(MdPerson, "user");
export const Role = wrapSVGIcon(MdPeople, "role");
export const Policy = wrapSVGIcon(MdPolicy, "policy");
export const Rename = wrapSVGIcon(BiRename, "rename");
export const Handle = wrapSVGIcon(MdAlternateEmail, "handle");
export const Sync = wrapSVGIcon(AiOutlineSync, "sync");
export const Search = wrapSVGIcon(PiMagnifyingGlassBold, "search");
export const UsedBy = wrapSVGIcon(PiTreeStructureBold, "used-by");
export const TreeView = wrapSVGIcon(PiTreeViewBold, "tree-view");
export const Auto = wrapSVGIcon(MdAutoAwesome, "auto");
export const Angle = wrapSVGIcon(TbAngle, "angle");
export const Table = wrapSVGIcon(FiTable, "table");
/** Each icon is a block of cells that shows the lines it names. */
export const Border = {
  None: wrapSVGIcon(TbBorderNone, "border-none"),
  Outside: wrapSVGIcon(TbBorderOuter, "border-outside"),
  BetweenRows: wrapSVGIcon(TbBorderHorizontal, "border-between-rows"),
  BetweenColumns: wrapSVGIcon(TbBorderVertical, "border-between-columns"),
  Top: wrapSVGIcon(TbBorderTop, "border-top"),
  Bottom: wrapSVGIcon(TbBorderBottom, "border-bottom"),
  Left: wrapSVGIcon(TbBorderLeft, "border-left"),
  Right: wrapSVGIcon(TbBorderRight, "border-right"),
};
export const Padding = {
  Vertical: wrapSVGIcon(TbSpacingVertical, "padding-vertical"),
  Horizontal: wrapSVGIcon(TbSpacingHorizontal, "padding-horizontal"),
  Each: wrapSVGIcon(TbBorderSides, "padding-each"),
};
export const Insert = {
  Row: {
    Above: wrapSVGIcon(TbRowInsertTop, "insert-row-above"),
    Below: wrapSVGIcon(TbRowInsertBottom, "insert-row-below"),
  },
  Col: {
    Left: wrapSVGIcon(TbColumnInsertLeft, "insert-col-left"),
    Right: wrapSVGIcon(TbColumnInsertRight, "insert-col-right"),
  },
};
export const Freeze = {
  Row: wrapSVGIcon(TbFreezeRow, "freeze-row"),
  Col: wrapSVGIcon(TbFreezeColumn, "freeze-col"),
  RowOff: FreezeRowOff,
  ColOff: FreezeColOff,
};
export const Wave = {
  Sawtooth: wrapSVGIcon(PiWaveSawtoothBold, "wave-sawtooth"),
  Sine: wrapSVGIcon(PiWaveSineBold, "wave-sine"),
  Triangle: wrapSVGIcon(PiWaveTriangleBold, "wave-triangle"),
  Square: wrapSVGIcon(PiWaveSquareBold, "wave-square"),
};
export const Align = {
  Right: wrapSVGIcon(MdAlignHorizontalRight, "align-right"),
  Left: wrapSVGIcon(MdAlignHorizontalLeft, "align-left"),
  XCenter: wrapSVGIcon(MdAlignHorizontalCenter, "align-x-center"),
  YCenter: wrapSVGIcon(MdAlignVerticalCenter, "align-y-center"),
  Top: wrapSVGIcon(MdAlignVerticalTop, "align-top"),
  Bottom: wrapSVGIcon(MdAlignVerticalBottom, "align-bottom"),
  BoxCenter: wrapSVGIcon(TbBoxModel2, "align-box-center"),
  BoxTopLeft: wrapSVGIcon(TbBoxAlignTopLeft, "align-box-top-left"),
};
export const Distribute = {
  X: wrapSVGIcon(MdHorizontalDistribute, "distribute-x"),
  Y: wrapSVGIcon(MdVerticalDistribute, "distribute-y"),
};
export const TextAlign = {
  Center: wrapSVGIcon(FaAlignCenter, "text-align-center"),
  Left: wrapSVGIcon(FaAlignLeft, "text-align-left"),
  Right: wrapSVGIcon(FaAlignRight, "text-align-right"),
};
export const Connect = wrapSVGIcon(TbPlugConnected, "connect");
export const Disconnect = wrapSVGIcon(TbPlugConnectedX, "disconnect");
export const Hardware = wrapSVGIcon(MdHardware, "hardware");
export const Network = wrapSVGIcon(MdSettingsEthernet, "network");
export const Serial = wrapSVGIcon(MdSettingsInputSvideo, "serial");
export const CAN = wrapSVGIcon(TbTopologyBus, "can");
export const Save = wrapSVGIcon(MdSaveAlt, "save");
export const Database = wrapSVGIcon(TbDatabase, "database");
export const DatabaseOff = wrapSVGIcon(TbDatabaseOff, "database-off");
export const Task = wrapSVGIcon(TbRadarFilled, "task");
export const Computer = wrapSVGIcon(MdComputer, "computer");
export const Link = wrapSVGIcon(MdLink, "link");
export const Attachment = wrapSVGIcon(GrAttachment, "attachment");
export const Drag = wrapSVGIcon(GrDrag, "drag");
export const Dynamic = wrapSVGIcon(TbLivePhoto, "dynamic");
export const Enable = wrapSVGIcon(MdOutlineMotionPhotosOn, "enable");
export const Disable = wrapSVGIcon(MdOutlineMotionPhotosOff, "disable");
export const Variable = wrapSVGIcon(TbVariable, "variable");
export const Type = wrapSVGIcon(MdTypeSpecimen, "type");
export const Array = wrapSVGIcon(MdDataArray, "array");
export const Label = wrapSVGIcon(MdLabel, "label");
export const Library = wrapSVGIcon(PiBooks, "library");
export const Swatches = wrapSVGIcon(PiSwatches, "swatches");
export const Sliders = wrapSVGIcon(PiSlidersHorizontalBold, "sliders");
export const Details = wrapSVGIcon(MdOutlineTableRows, "details");
export const LinkExternal = wrapSVGIcon(BiLinkExternal, "link-external");
export const Access = wrapSVGIcon(MdShield, "access");
export const JSON = wrapSVGIcon(MdDataObject, "json");
export const Video = wrapSVGIcon(MdVideocam, "video");
export const Guide = wrapSVGIcon(MdBook, "guide");
export const Focus = wrapSVGIcon(MdFilterCenterFocus, "focus");
export const OpenInNewWindow = wrapSVGIcon(MdOutlineOpenInNew, "open-in-new-window");
export const MoveToMainWindow = wrapSVGIcon(MdOutlineWebAsset, "move-to-main-window");
export const SplitX = wrapSVGIcon(VscSplitHorizontal, "split-x");
export const SplitY = wrapSVGIcon(VscSplitVertical, "split-y");
export const AutoFitWidth = wrapSVGIcon(TbArrowAutofitWidth, "auto-fit-width");
export const MergeCells = wrapSVGIcon(RiMergeCellsHorizontal, "merge-cells");
export const UnmergeCells = wrapSVGIcon(RiSplitCellsHorizontal, "unmerge-cells");
export const Commit = wrapSVGIcon(MdCommit, "commit");
export const Snooze = wrapSVGIcon(IoNotificationsOff, "snooze");
export const Log = wrapSVGIcon(FaStream, "log");
export const Tare = wrapSVGIcon(FaCreativeCommonsZero, "tare");
export const Rotate = wrapSVGIcon(GrRotateRight, "rotate");
export const RotateGroup = {
  CW: wrapSVGIcon(MdRotateRight, "rotate-group-cw"),
  CCW: wrapSVGIcon(MdRotateLeft, "rotate-group-ccw"),
};
export const Layers = wrapSVGIcon(TbStack2, "layers");
export const Arrange = wrapSVGIcon(LuBringToFront, "arrange");
export const RotateAroundCenter = {
  CW: wrapSVGIcon(MdRotate90DegreesCw, "rotate-around-center-cw"),
  CCW: wrapSVGIcon(MdRotate90DegreesCcw, "rotate-around-center-ccw"),
};
export const Straighten = wrapSVGIcon(TbStrokeStraight, "straighten");
// Tabler names a flip icon by its mirror axis, so a horizontal flip draws the vertical
// axis.
export const Flip = {
  Horizontal: wrapSVGIcon(TbFlipVertical, "flip-horizontal"),
  Vertical: wrapSVGIcon(TbFlipHorizontal, "flip-vertical"),
};
export const Order = {
  Front: wrapSVGIcon(TbArrowBarToUp, "order-front"),
  Forward: wrapSVGIcon(TbArrowUp, "order-forward"),
  Backward: wrapSVGIcon(TbArrowDown, "order-backward"),
  Back: wrapSVGIcon(TbArrowBarToDown, "order-back"),
};
export const Text = wrapSVGIcon(MdTextFields, "text");
export const TextStyle = wrapSVGIcon(PiTextAa, "text-style");
/** The kinds of shape in a drawing, in one outline style. */
export const Shape = {
  Path: wrapSVGIcon(LuSpline, "shape-path"),
  Rectangle: wrapSVGIcon(LuSquare, "shape-rectangle"),
  Circle: wrapSVGIcon(LuCircle, "shape-circle"),
  Polygon: wrapSVGIcon(LuPentagon, "shape-polygon"),
  Polyline: wrapSVGIcon(LuWaypoints, "shape-polyline"),
  Line: wrapSVGIcon(LuSlash, "shape-line"),
  Text: wrapSVGIcon(LuType, "shape-text"),
  Image: wrapSVGIcon(LuImage, "shape-image"),
  Copy: wrapSVGIcon(LuCopy, "shape-copy"),
  Group: wrapSVGIcon(LuGroup, "shape-group"),
};
export const Value = wrapSVGIcon(GoNumber, "value");
export const Calendar = wrapSVGIcon(MdCalendarToday, "calendar");
export const Timeline = wrapSVGIcon(LuChartNoAxesGantt, "timeline");
export const Release = wrapSVGIcon(MdNewReleases, "release");
export const OpenExternal = wrapSVGIcon(MdArrowOutward, "open-external");
export const Feedback = wrapSVGIcon(MdFeedback, "feedback");
export const Calculation = wrapSVGIcon(MdCalculate, "calculation");
export const Binary = wrapSVGIcon(PiBinary, "binary");
export const Decimal = wrapSVGIcon(TbDecimal, "decimal");
export const Scientific = wrapSVGIcon(MdOutlineScience, "scientific");
export const Engineering = wrapSVGIcon(TbLetterE, "engineering");
export const String = wrapSVGIcon(VscSymbolString, "string");
export const UUID = wrapSVGIcon(TbFingerprint, "uuid");
export const Bytes = wrapSVGIcon(TbFileDigit, "bytes");
export const Control = wrapSVGIcon(MdOutlineControlCamera, "control");
export const Sound = wrapSVGIcon(FaMicrophone, "sound");
export const Function = wrapSVGIcon(TbMathFunction, "function");
export const Visible = wrapSVGIcon(MdOutlineVisibility, "visible");
export const Hidden = wrapSVGIcon(MdOutlineVisibilityOff, "invisible");
export const Virtual = wrapSVGIcon(TbCircleLetterVFilled, "virtual");
export const Explore = wrapSVGIcon(MdOutlineExplore, "explore");
export const Filter = wrapSVGIcon(MdOutlineFilterList, "filter");
export const StarFilled = wrapSVGIcon(FaStar, "star-filled");
export const StarOutlined = wrapSVGIcon(FaRegStar, "star-outlined");
export const Heart = wrapSVGIcon(IoMdHeart, "heart");
export const StrokeWidth = wrapSVGIcon(BsBorderWidth, "stroke-width");
export const Downsample = wrapSVGIcon(MdBlurLinear, "downsample");
export const Waveform = wrapSVGIcon(PiWaveformBold, "waveform");
export const Port = wrapSVGIcon(LuEthernetPort, "port");
export const Terminal = wrapSVGIcon(IoTerminal, "terminal");
export const TerminalOutline = wrapSVGIcon(IoTerminalOutline, "terminal-outline");
export const Map = wrapSVGIcon(MdOutlineMap, "map");
export const Scale = wrapSVGIcon(TbRuler2, "scale");
export const Linear = wrapSVGIcon(MdOutlineLinearScale, "linear");
export const None = wrapSVGIcon(TbCircleDashed, "none");
export const Arc = wrapSVGIcon(TbChartArcs, "arc");
export const ArcFlow = wrapSVGIcon(IoIosArrowRoundForward, "arc-flow");
export const Module = wrapSVGIcon(BsBox, "module");
export const ArcFunc = wrapSVGIcon(LuSquareFunction, "arc-func");
export const Select = wrapSVGIcon(TbArrowsSplit, "select");
export const Notification = wrapSVGIcon(IoNotifications, "notification");
export const Status = wrapSVGIcon(IoNotifications, "status");
export const InProgress = wrapSVGIcon(RiProgress4Line, "in-progress");
export const Completed = wrapSVGIcon(RiProgress8Line, "completed");
export const ToDo = wrapSVGIcon(RiProgress1Line, "to-do");
export const Constant = wrapSVGIcon(VscSymbolConstant, "constant");
export const Enumeration = wrapSVGIcon(VscSymbolEnum, "enumeration");
export const Boolean = wrapSVGIcon(RxComponentBoolean, "boolean");
export const True = wrapSVGIcon(FaCheck, "true");
export const False = wrapSVGIcon(FaXmark, "false");
export const KebabMenu = wrapSVGIcon(MdMoreVert, "kebab-menu");
export const Annotation = wrapSVGIcon(MdComment, "annotation");
export const Click = wrapSVGIcon(HiCursorClick, "click");
export const Contrast = wrapSVGIcon(MdContrast, "contrast");
export const DarkMode = wrapSVGIcon(MdDarkMode, "dark-mode");
export const LightMode = wrapSVGIcon(MdLightMode, "light-mode");
export const Safety = wrapSVGIcon(FaHelmetSafety, "safety");
export const CSV = wrapSVGIcon(PiFileCsv, "csv");
export const Reset = wrapSVGIcon(RxReset, "reset");
export const FillColor = wrapSVGIcon(IoMdColorFill, "fill-color");
export const StrokeColor = wrapSVGIcon(MdBorderColor, "stroke-color");
export const Logout = wrapSVGIcon(MdLogout, "logout");
export const Dashboard = wrapSVGIcon(RiDashboardFill, "dashboard");
export const Err = wrapSVGIcon(MdError, "error");

export interface CreateProps extends Omit<IconProps, "topRight"> {}

interface Resolve {
  (icon?: ReactElement | string, overrides?: IconProps): ReactElement | undefined;

  (icon: ReactElement | string, overrides?: IconProps): ReactElement;
}

const icons = {
  Pause,
  Play,
  Stop,
  Circle,
  Edit,
  EditOff,
  Add,
  Subtract,
  Copy,
  Crop,
  Cut,
  Paste,
  Undo,
  Redo,
  Close,
  CloseThin,
  Info,
  Warning,
  Check,
  Refresh,
  Delete,
  Eraser,
  Time,
  TimeOutline,
  Acquire,
  Analyze,
  UsageData,
  Concepts,
  Visualize,
  Visualization,
  Panel,
  LinePlot,
  Expand,
  Collapse,
  Core,
  Component,
  Loading,
  Schematic,
  Caret,
  Settings,
  Reference,
  UsedBy,
  Bolt,
  Download,
  DownloadData,
  Import,
  Export,
  Range,
  Redline,
  Node,
  Channel,
  Resources,
  Group,
  Ungroup,
  Lock,
  Unlock,
  Secret,
  APIKey,
  About,
  Certificate,
  Project,
  Box,
  Boxes,
  Python,
  TypeScript,
  NodeJS,
  Browser,
  CPlusPlus,
  NPM,
  PNPM,
  Yarn,
  QuestionMark,
  Code,
  Menu,
  Sidebar,
  Logo,
  Arrow,
  Keyboard,
  Tooltip,
  Annotate,
  Zoom,
  Selection,
  Pan,
  Rule,
  User,
  Role,
  Policy,
  Rename,
  Sync,
  Search,
  Auto,
  Table,
  Wave,
  Align,
  TextAlign,
  Connect,
  Disconnect,
  Hardware,
  Network,
  Serial,
  CAN,
  Save,
  Database,
  DatabaseOff,
  Task,
  Device,
  Computer,
  Link,
  Attachment,
  Drag,
  Dynamic,
  Enable,
  Disable,
  Variable,
  Type,
  Array,
  Label,
  Library,
  Swatches,
  Details,
  LinkExternal,
  Access,
  JSON,
  Video,
  Guide,
  Focus,
  OpenInNewWindow,
  View,
  MoveToMainWindow,
  SplitX,
  SplitY,
  AutoFitWidth,
  MergeCells,
  UnmergeCells,
  Commit,
  Snooze,
  Log,
  Tare,
  Rotate,
  Text,
  TextStyle,
  Value,
  Calendar,
  Release,
  OpenExternal,
  Feedback,
  Calculation,
  Binary,
  Decimal,
  Scientific,
  Engineering,
  String,
  UUID,
  Bytes,
  Control,
  Rack,
  Units,
  Bridge,
  Sound,
  Function,
  Visible,
  Hidden,
  Virtual,
  Explore,
  Filter,
  StarFilled,
  StarOutlined,
  Heart,
  Map,
  Linear,
  None,
  New,
  Constant,
  Enumeration,
  Scale,
  Terminal,
  TerminalOutline,
  Arc,
  ArcFlow,
  Module,
  ArcFunc,
  Select,
  Notification,
  InProgress,
  Completed,
  ToDo,
  Boolean,
  Annotation,
  CSV,
  Valve,
  Safety,
  Process,
  Fitting,
  Pump,
  Reset,
  Status,
  FillColor,
  Dashboard,
  StrokeColor,
  Logout,
  Err,
};

export const resolve = ((
  icon?: ReactElement | string | undefined,
  overrides?: IconProps,
): ReactElement | undefined => {
  if (icon == null) return;
  if (typeof icon === "string") {
    const C = deep.get<FC<IconProps>>(icons, icon);
    if (C == null) throw new Error(`Unable to find icon with path ${icon} in registry`);
    return <C {...overrides} />;
  }
  return cloneElement(icon, overrides);
}) as Resolve;
