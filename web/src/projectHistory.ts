export type Revision={ID:string;Task:string;Session:string;Path:string;State:string;At:number}
export function groups(rows:Revision[]){
 const result=new Map<string,Revision[]>()
 for(const row of rows.slice().reverse()){
 const key=row.Task||row.ID
 if(!result.has(key))result.set(key,[])
 result.get(key)!.push(row)
 }
 return [...result.values()]
}
export async function applyRows(rows:Revision[],run:(r:Revision)=>Promise<void>){

 for(const r of rows){if(r.State!=='pending')continue
 await run(r)}
}
