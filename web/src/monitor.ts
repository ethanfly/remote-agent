type Sample={Sum:number;Known:number}
export type Metric=Record<'First'|'Prepare'|'Call'|'Total'|'Tokens'|'Cache'|'Input'|'Output',Sample>&{
 Count:number;Success:number;Timeout:number;Cost:number;Priced:number;Price:Record<'Input'|'Cache'|'Output',number>|null
}
export function sample(s:Sample,count:number,mean=false){
 if(!s.Known)return '未知'
 const value=mean?Math.round(s.Sum/s.Known)+' ms':String(s.Sum)
 return value+(s.Known<count?'（'+(count-s.Known)+' 次未知）':'')
}
export function estimate(m:Pick<Metric,'Priced'|'Count'|'Cost'>){
 if(!m.Priced)return '未知'
 return '¥'+Number(m.Cost.toPrecision(8))+(m.Priced<m.Count?'（另有 '+(m.Count-m.Priced)+' 次未知）':'')
}
