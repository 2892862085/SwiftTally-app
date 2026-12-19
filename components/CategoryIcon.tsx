import {
  PawPrint,
  ForkKnife,
  Coffee,
  House,
  ShoppingCart,
  ShoppingBag,
  Bus,
  Train,
  AirplaneTilt,
  GameController,
  Gift,
  Stethoscope,
  BookOpen,
  Wallet,
  Bank,
  CreditCard,
  Money,
  Lightning,
  WifiHigh,
  Package,
  Heart,
  Flower,
  Star,
  MusicNote,
} from '@phosphor-icons/react'
import type { Category } from '@/lib/api'
import { expenseCats, incomeCats } from '@/lib/ledger'
export const icons = {
  paw: PawPrint,
  meal: ForkKnife,
  coffee: Coffee,
  house: House,
  cart: ShoppingCart,
  bag: ShoppingBag,
  bus: Bus,
  train: Train,
  travel: AirplaneTilt,
  game: GameController,
  gift: Gift,
  health: Stethoscope,
  book: BookOpen,
  wallet: Wallet,
  bank: Bank,
  card: CreditCard,
  money: Money,
  bolt: Lightning,
  wifi: WifiHigh,
  box: Package,
  heart: Heart,
  flower: Flower,
  star: Star,
  music: MusicNote,
}
export const labels = [
  '猫爪',
  '餐饮',
  '咖啡',
  '居住',
  '购物',
  '日用',
  '公交',
  '地铁',
  '旅行',
  '娱乐',
  '礼物',
  '医疗',
  '学习',
  '钱包',
  '银行',
  '银行卡',
  '收入',
  '电费',
  '网络',
  '包裹',
  '爱心',
  '花朵',
  '星星',
  '音乐',
]
const legacy: Record<string, string> = {
  'bowl-food': 'meal',
  'shopping-bag': 'bag',
  'first-aid': 'health',
  'paw-print': 'paw',
  'game-controller': 'game',
  airplane: 'travel',
  'dots-three': 'box',
  briefcase: 'wallet',
}
export function iconValue(value = '') {
  if (value.startsWith('svg:') || value.startsWith('data:image/png;base64,')) return value
  const name = value.replace(/^builtin:/, '')
  return 'builtin:' + (Object.hasOwn(icons, name) ? name : Object.hasOwn(legacy, name) ? legacy[name] : 'paw')
}
export function CategoryIcon({ value }: { value?: string }) {
  const icon = iconValue(value)
  if (icon.startsWith('svg:') || icon.startsWith('data:')) {
    const src = icon.startsWith('svg:')
      ? 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(icon.slice(4))
      : icon
    return (
      <span className="mark customMark">
        <img alt="" width={28} height={28} src={src} />
      </span>
    )
  }
  const key = icon.slice(8) as keyof typeof icons
  const Icon = icons[key]
  return (
    <span className={'mark ' + ['', 'sand', 'sky', 'peach'][Object.keys(icons).indexOf(key) % 4]}>
      <Icon size={23} weight="duotone" />
    </span>
  )
}
export function categoryNames(cats: Category[], income = false) {
  const builtin = income ? incomeCats : expenseCats
  const list = cats.filter((c) => c.kind === (income ? 'income' : 'expense'))
  const names = list.filter((c) => !c.archived).map((c) => c.name)
  if (!list.length) return builtin
  return [...new Set([...builtin.filter((n) => names.includes(n)), ...names])]
}
