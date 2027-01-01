import { useEffect, useRef, type DependencyList } from 'react'

// A device read may itself require approval. Defer the first submission while
// away, but keep an issued request alive when the user visits the approvals page.
// Only changing the query or leaving the workspace invalidates its result.
export function useAgentRead(hidden: boolean, start: (signal: AbortSignal) => void, deps: DependencyList, delay = 0) {
  const issued = useRef<AbortController | null>(null)
  useEffect(() => () => {
    issued.current?.abort()
    issued.current = null
  }, deps)

  useEffect(() => {
    if (hidden || issued.current) return
    const timer = window.setTimeout(() => {
      const controller = new AbortController()
      issued.current = controller
      start(controller.signal)
    }, delay)
    return () => window.clearTimeout(timer)
  }, [hidden, delay, ...deps])
}
