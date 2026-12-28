import React from 'react'
import Heading from '@theme/Heading'
import useBrokenLinks from '@docusaurus/useBrokenLinks'
import site from '../../../site.json'

// 默认主题移除了一级标题的 id。保留原有书签，同时让构建检查这些锚点。
export default function DocumentHeading({as, id, children, ...props}) {
  const links = useBrokenLinks()
  if (as !== 'h1') {
    return <Heading as={as} id={id} {...props}>{children}</Heading>
  }
  if (id) links.collectAnchor(id)
  return (
    <>
      {id === site.name && <div className="project-kind">{site.kind}</div>}
      <h1 id={id} className="anchor" {...props}>{children}</h1>
    </>
  )
}
