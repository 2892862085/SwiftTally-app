'use client'
import { useState, type ChangeEvent } from 'react'
import { DownloadSimple, Plus, UploadSimple, PencilSimple } from '@phosphor-icons/react'
import { useApp } from './context'
import { Field, Form, Segment } from './UI'
import { categories, request, type Category } from '@/lib/api'
import { download } from './Csv'
import { icons, labels, iconValue, CategoryIcon } from './CategoryIcon'

function exportItem(c: Category) {
  const value = iconValue(c.icon)
  const icon = value.startsWith('builtin:')
    ? { type: 'builtin', id: value.slice(8) }
    : value.startsWith('svg:')
      ? { type: 'svg', svg: value.slice(4) }
      : { type: 'png', png: value }
  return { name: c.name, kind: c.kind, icon }
}
type Imported = {
  name: string
  kind: string
  icon?: { type: string; id?: string; svg?: string; png?: string }
  svg?: string
}
function importItem(item: Imported) {
  const { name, kind, icon } = item
  if (typeof name !== 'string' || !name.trim() || !['expense', 'income'].includes(kind))
    throw Error('每个分类都需要名称和收支类型')
  const svg = icon?.svg?.trim() || item.svg?.trim()
  let value = 'builtin:paw'
  if (icon?.type === 'png') {
    if (!icon.png?.startsWith('data:image/png;base64,')) throw Error('PNG 数据不完整')
    value = icon.png
  } else if (icon?.type === 'builtin') value = 'builtin:' + (icon.id || 'paw')
  else if (svg) value = 'svg:' + svg
  else if (icon && icon.type !== 'svg') throw Error('无法识别的图标类型')
  return { name, kind, icon: value }
}
type Draft = { name: string; kind: Category['kind']; icon: string; existing?: Category }
export function CategoryManager() {
  const { index, refreshBooks, book } = useApp()
  const [draft, edit] = useState<Draft>()
  const [selected, select] = useState<string[]>([]),
    [error, fail] = useState(''),
    [message, show] = useState('')
  const [mode, setMode] = useState('内置图标'),
    [busy, setBusy] = useState(false)
  const [preview, review] = useState<ReturnType<typeof importItem>[]>([])
  const all = index.categories.filter((c) => !c.archived)
  function start(c?: Category) {
    const icon = iconValue(c?.icon)
    edit({ existing: c, name: c?.name || '', kind: c?.kind || 'expense', icon })
    setMode(icon.startsWith('svg:') ? 'SVG' : icon.startsWith('data:') ? 'PNG' : '内置图标')
    show('')
    fail('')
    review([])
  }
  async function changed(msg: string) {
    await refreshBooks()
    show(msg)
    fail('')
    edit(undefined)
    select([])
    review([])
  }
  async function readImport(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0]
    e.target.value = ''
    if (!file) return
    fail('')
    show('')
    review([])
    try {
      if (file.size > 16 * 1024 * 1024) throw Error('文件不能超过 16 MB')
      const data = JSON.parse((await file.text()).replace(/^\uFEFF/, '')),
        items = Array.isArray(data) ? data : data.categories
      if (!Array.isArray(items) || items.length < 1 || items.length > 500)
        throw Error('请选择包含 1 至 500 个分类的 JSON 文件')
      review(items.map(importItem))
    } catch (err) {
      fail((err as Error).message)
    }
  }
  async function perform(action: () => Promise<void>) {
    if (busy) return
    setBusy(true)
    fail('')
    try {
      await action()
    } catch (e) {
      fail((e as Error).message)
    } finally {
      setBusy(false)
    }
  }
  if (draft) {
    const c = draft.existing
    return (
      <Form
        submit={c ? '保存分类' : '添加分类'}
        onSave={async () => {
          const name = draft.name.trim(),
            icon = iconValue(draft.icon)
          if (!name) throw Error('请填写分类名称')
          if (mode === 'PNG' && !draft.icon.startsWith('data:')) throw Error('请选择 PNG 图片')
          if (!c && all.some((x) => x.kind === draft.kind && x.name === name)) throw Error('已存在同名分类')
          if (c) await categories.edit(index.bookId, c.id, { name, icon }, c.version)
          else await categories.create(index.bookId, { name, kind: draft.kind, icon })
          await changed('已保存「' + name + '」')
        }}
      >
        <div className="between">
          <button
            type="button"
            className="link"
            onClick={() => {
              edit(undefined)
              fail('')
            }}
          >
            返回分类列表
          </button>
          <CategoryIcon value={draft.icon} />
        </div>
        {!c && (
          <Segment
            values={['支出', '收入']}
            current={draft.kind === 'income' ? '收入' : '支出'}
            choose={(v) => edit({ ...draft, kind: v === '收入' ? 'income' : 'expense' })}
          />
        )}
        <Field title="分类名称">
          <input
            required
            maxLength={24}
            value={draft.name}
            onChange={(e) => edit({ ...draft, name: e.target.value })}
          />
        </Field>
        <Segment
          values={['内置图标', 'PNG', 'SVG']}
          current={mode}
          choose={(m) => {
            if (m !== mode) {
              setMode(m)
              fail('')
              edit({ ...draft, icon: 'builtin:paw' })
            }
          }}
        />
        {mode === '内置图标' && (
          <div className="iconLibrary">
            {Object.keys(icons).map((key, i) => (
              <button
                key={key}
                type="button"
                aria-label={labels[i] + '图标'}
                aria-pressed={draft.icon === 'builtin:' + key}
                onClick={() => edit({ ...draft, icon: 'builtin:' + key })}
              >
                <CategoryIcon value={'builtin:' + key} />
              </button>
            ))}
          </div>
        )}
        {mode === 'PNG' && (
          <Field title="PNG 图片（256 KB 以内，最长边 1024 像素）">
            <input
              type="file"
              accept="image/png"
              onChange={(e) => {
                const file = e.target.files?.[0]
                if (!file) return
                if (file.size > 262144 || file.type !== 'image/png') {
                  fail('请选择 256 KB 以内的 PNG 图标')
                  return
                }
                const reader = new FileReader()
                reader.onload = () => {
                  fail('')
                  edit({ ...draft, icon: String(reader.result) })
                }
                reader.readAsDataURL(file)
              }}
            />
          </Field>
        )}
        {mode === 'SVG' && (
          <Field title="阿里 iconfont SVG 代码">
            <textarea
              rows={5}
              maxLength={65536}
              placeholder="粘贴含 path 的完整 SVG，留空使用猫爪"
              value={draft.icon.startsWith('svg:') ? draft.icon.slice(4) : ''}
              onChange={(e) =>
                edit({
                  ...draft,
                  icon: e.target.value.trim() ? 'svg:' + e.target.value.trim() : 'builtin:paw',
                })
              }
            />
          </Field>
        )}
        {error && <p className="error">{error}</p>}
        {c && (
          <button
            type="button"
            className="link"
            onClick={() =>
              perform(async () => {
                await categories.edit(index.bookId, c.id, { archived: true }, c.version)
                await changed('已停用，历史流水仍可查看')
              })
            }
          >
            停用分类
          </button>
        )}
      </Form>
    )
  }
  return (
    <div className="stack">
      <div className="between">
        <b>{book.name}</b>
        <button className="soft" onClick={() => start()}>
          <Plus />
          新建分类
        </button>
      </div>
      <div className="flex flex-wrap gap-2">
        <button
          className="link"
          onClick={() => select(selected.length === all.length ? [] : all.map((c) => c.id))}
        >
          {selected.length === all.length && all.length ? '取消全选' : '全选'}
        </button>
        <button
          disabled={!selected.length}
          className="soft"
          onClick={() =>
            download(
              '爪爪分类.json',
              JSON.stringify(
                { version: 1, categories: all.filter((c) => selected.includes(c.id)).map(exportItem) },
                null,
                2,
              ),
              'application/json',
            )
          }
        >
          <DownloadSimple />
          导出 JSON ({selected.length})
        </button>
        <label className="soft cursor-pointer relative">
          <UploadSimple />
          导入 JSON
          <input
            className="fileOverlay"
            type="file"
            aria-label="导入分类 JSON"
            accept=".json,application/json"
            onChange={readImport}
          />
        </label>
      </div>
      {preview.length > 0 && (
        <div className="notice">
          将导入 {preview.length} 个分类，同方向同名分类会更新图标并恢复为可用。
          <div className="flex gap-3">
            <button
              disabled={busy}
              className="link"
              onClick={() =>
                perform(async () => {
                  await request('POST', '/books/' + index.bookId + '/category-import', {
                    body: { items: preview },
                  })
                  await changed('已导入 ' + preview.length + ' 个分类')
                })
              }
            >
              确认导入
            </button>
            <button className="link" onClick={() => review([])}>
              取消
            </button>
          </div>
        </div>
      )}
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {message && (
        <p className="notice" role="status">
          {message}
        </p>
      )}
      {['支出', '收入', '已停用'].map((group, i) => (
        <div key={group}>
          <h3>{group}</h3>
          <div className="catalogList">
            {index.categories
              .filter((c) => (i === 2 ? c.archived : !c.archived && c.kind === (i ? 'income' : 'expense')))
              .map((c) => (
                <div key={c.id}>
                  <CategoryIcon value={c.icon} />
                  {c.archived ? (
                    <>
                      <span className="grow">{c.name}</span>
                      <button
                        className="link"
                        onClick={() =>
                          perform(async () => {
                            await categories.edit(index.bookId, c.id, { archived: false }, c.version)
                            await changed('已恢复分类')
                          })
                        }
                      >
                        恢复
                      </button>
                    </>
                  ) : (
                    <>
                      <label className="flex items-center gap-2 grow">
                        <input
                          type="checkbox"
                          checked={selected.includes(c.id)}
                          onChange={(e) =>
                            select(
                              e.target.checked ? [...selected, c.id] : selected.filter((id) => id !== c.id),
                            )
                          }
                        />
                        {c.name}
                      </label>
                      <button className="icon" aria-label={'编辑' + c.name} onClick={() => start(c)}>
                        <PencilSimple size={20} />
                      </button>
                    </>
                  )}
                </div>
              ))}
          </div>
        </div>
      ))}
    </div>
  )
}
