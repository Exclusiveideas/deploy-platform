import { createContext, useContext, useEffect, useState, type ComponentProps } from 'react'
import { useApi } from './api'

// The pages have real addresses, so the back button and shared links work.
const Nav = createContext({ path: '/', go: (_to: string) => {} })

export function NavProvider({ children }: { children: React.ReactNode }) {
  const [path, setPath] = useState(location.pathname)
  useEffect(() => {
    const back = () => setPath(location.pathname)
    addEventListener('popstate', back)
    return () => removeEventListener('popstate', back)
  }, [])
  const go = (to: string) => {
    if (to === location.pathname) return
    history.pushState(null, '', to)
    setPath(to)
  }
  return <Nav value={{ path, go }}>{children}</Nav>
}

export const useNav = () => useContext(Nav)

// Link opens a page of the dashboard. In the demo, addresses start with /demo.
export function Link({ to, ...rest }: { to: string } & ComponentProps<'a'>) {
  const { go } = useNav()
  const { base } = useApi()
  const href = base + to || '/'
  return (
    <a
      {...rest}
      href={href}
      onClick={(e) => {
        if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        go(href)
        scrollTo(0, 0)
      }}
    />
  )
}

export function useTitle(title: string) {
  useEffect(() => {
    document.title = title
  }, [title])
}
