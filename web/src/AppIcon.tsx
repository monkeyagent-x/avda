import type { ComponentType, SVGProps } from "react";
import {
  ArrowDownTrayIcon,
  ArrowPathIcon,
  ArrowTopRightOnSquareIcon,
  CalendarDaysIcon,
  CheckIcon,
  ChevronDownIcon,
  ClockIcon,
  CircleStackIcon,
  Cog6ToothIcon,
  DocumentMagnifyingGlassIcon,
  DocumentTextIcon,
  EyeIcon,
  EyeSlashIcon,
  FunnelIcon,
  FilmIcon,
  FolderIcon,
  HomeIcon,
  InboxStackIcon,
  LinkIcon,
  MagnifyingGlassIcon,
  PhotoIcon,
  PlayIcon,
  PlusIcon,
  QueueListIcon,
  RectangleStackIcon,
  ServerStackIcon,
  ShareIcon,
  ShieldCheckIcon,
  SparklesIcon,
  TvIcon,
  UserIcon,
  VideoCameraIcon,
  ViewfinderCircleIcon,
  WrenchScrewdriverIcon,
  XMarkIcon,
} from "@heroicons/react/24/outline";

export type AppIconName =
  | "home" | "tasks" | "activity" | "download" | "watch" | "jellyfin" | "folder" | "search"
  | "settings" | "notion" | "workflow" | "refresh" | "discover" | "target" | "collection"
  | "eye" | "eye-off" | "calendar" | "user" | "clock" | "link" | "external" | "plus"
  | "check" | "close" | "sparkle" | "play" | "image" | "chevron-down"
  | "server" | "database" | "document" | "filter" | "tv" | "shield" | "wrench" | "inbox" | "metadata" | "video" | "film";

type IconComponent = ComponentType<SVGProps<SVGSVGElement>>;

const icons: Record<AppIconName, IconComponent> = {
  home: HomeIcon,
  tasks: QueueListIcon,
  activity: ClockIcon,
  download: ArrowDownTrayIcon,
  watch: CalendarDaysIcon,
  jellyfin: FilmIcon,
  folder: FolderIcon,
  search: MagnifyingGlassIcon,
  settings: Cog6ToothIcon,
  notion: DocumentTextIcon,
  workflow: ShareIcon,
  refresh: ArrowPathIcon,
  discover: SparklesIcon,
  target: ViewfinderCircleIcon,
  collection: RectangleStackIcon,
  eye: EyeIcon,
  "eye-off": EyeSlashIcon,
  calendar: CalendarDaysIcon,
  user: UserIcon,
  clock: ClockIcon,
  link: LinkIcon,
  external: ArrowTopRightOnSquareIcon,
  plus: PlusIcon,
  check: CheckIcon,
  close: XMarkIcon,
  sparkle: SparklesIcon,
  play: PlayIcon,
  image: PhotoIcon,
  "chevron-down": ChevronDownIcon,
  server: ServerStackIcon,
  database: CircleStackIcon,
  document: DocumentTextIcon,
  filter: FunnelIcon,
  tv: TvIcon,
  shield: ShieldCheckIcon,
  wrench: WrenchScrewdriverIcon,
  inbox: InboxStackIcon,
  metadata: DocumentMagnifyingGlassIcon,
  video: VideoCameraIcon,
  film: FilmIcon,
};

export function AppIcon({ name, size = 18, strokeWidth = 1.7, ...props }: SVGProps<SVGSVGElement> & { name: AppIconName; size?: number; strokeWidth?: number }) {
  const Icon = icons[name];
  return <Icon {...props} width={size} height={size} strokeWidth={strokeWidth} aria-hidden="true" focusable="false" />;
}
